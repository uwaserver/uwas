package cache

import (
	"container/list"
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const shardCount = 256

// lruPromotionRate samples LRU promotions: only ~1-in-N reads take the
// shard write lock to MoveToFront. Hot entries still cross this threshold
// frequently enough to escape eviction; cold reads no longer serialize on
// the write lock. Refs: refactor.md P14.
const lruPromotionRate = 16

// MemoryCache is a sharded in-memory cache with LRU eviction.
type MemoryCache struct {
	shards        [shardCount]shard
	maxBytes      int64
	usedBytes     atomic.Int64
	hits          atomic.Int64
	misses        atomic.Int64
	stales        atomic.Int64
	cleanupMu     sync.Mutex
	cleanupCancel context.CancelFunc
}

type shard struct {
	mu        sync.RWMutex
	items     map[string]*entry
	lru       *list.List
	readCount atomic.Uint64 // sampled in Get to debounce LRU promotion
}

type entry struct {
	key     string
	resp    *CachedResponse
	size    int64
	element *list.Element
}

// NewMemoryCache creates a memory cache with the given byte limit.
func NewMemoryCache(maxBytes int64) *MemoryCache {
	mc := &MemoryCache{maxBytes: maxBytes}
	for i := range mc.shards {
		mc.shards[i].items = make(map[string]*entry)
		mc.shards[i].lru = list.New()
	}
	return mc
}

// Get looks up a key and returns the response and cache status.
func (mc *MemoryCache) Get(key string) (*CachedResponse, string) {
	s := mc.getShard(key)
	s.mu.RLock()
	e, ok := s.items[key]
	s.mu.RUnlock()

	if !ok {
		mc.misses.Add(1)
		return nil, StatusMiss
	}

	resp := e.resp

	if resp.IsFresh() {
		// Sampled LRU promotion: only ~1-in-lruPromotionRate hits take
		// the shard write lock. Hot keys cross the sample threshold
		// often enough to stay near the front of the list; under heavy
		// read load this cuts shard write-lock contention by ~Nx. The
		// MoveToFront docs state it is a no-op when e.element has been
		// removed by a racing Delete/Set, so the existing RLock→Lock
		// hand-off semantics are preserved.
		if s.readCount.Add(1)%lruPromotionRate == 0 {
			s.mu.Lock()
			s.lru.MoveToFront(e.element)
			s.mu.Unlock()
		}
		mc.hits.Add(1)
		return resp, StatusHit
	}

	if resp.IsStale() {
		mc.stales.Add(1)
		return resp, StatusStale
	}

	// Expired beyond grace — treat as miss
	mc.misses.Add(1)
	return nil, StatusMiss
}

// Bookkeeping a cache entry costs beyond the bytes of its body and headers:
// the entry, its list element, the map slot and the CachedResponse and header
// map. Measured at about 700 bytes for a one-header entry and about 100 bytes
// more per further header. Without it an entry with a tiny body is counted at
// a tenth of the memory it holds.
const (
	memEntryOverhead  = 640
	memHeaderOverhead = 96
)

// memoryCost is the amount an entry is charged against the memory limit: the
// response, its key (a URL with a long query string is a long key held for as
// long as the entry lives) and the per-entry bookkeeping (F14700).
func memoryCost(key string, resp *CachedResponse) int64 {
	return resp.Size() + int64(len(key)) + memEntryOverhead + memHeaderOverhead*int64(len(resp.Headers))
}

// Set stores a response in the cache.
func (mc *MemoryCache) Set(key string, resp *CachedResponse) {
	mc.set(key, resp, false, nil)
}

// set returns the response to serve even when it cannot fit in memory.
// A promotion expects a miss and a refresh expects its stale entry.
// Check for a live replacement under the same lock as the insertion.
func (mc *MemoryCache) set(key string, resp *CachedResponse, conditional bool, expected *CachedResponse) *CachedResponse {
	size := memoryCost(key, resp)
	s := mc.getShard(key)

	s.mu.Lock()
	defer s.mu.Unlock()

	// If key exists, remove old entry first
	if old, ok := s.items[key]; ok {
		if conditional && old.resp != expected && !old.resp.IsExpired() {
			return old.resp
		}
		mc.usedBytes.Add(-old.size)
		s.lru.Remove(old.element)
		delete(s.items, key)
	}

	// An entry larger than the whole limit can never be stored; evicting for it
	// would only empty the shard (F18900).
	if size > mc.maxBytes {
		return resp
	}

	// Eviction frees room in this shard only. When even emptying it could not
	// make room (the rest is held by the other shards), evicting would throw
	// away the shard's entries and still store nothing: with the cache full,
	// every response larger than a shard's share flushed one (F67901).
	if need := mc.usedBytes.Load() + size - mc.maxBytes; need > 0 {
		var freeable int64
		for el := s.lru.Back(); el != nil && freeable < need; el = el.Prev() {
			freeable += el.Value.(*entry).size
		}
		if freeable < need {
			return resp
		}
	}

	// Evict LRU entries from this shard if over global memory limit
	for mc.usedBytes.Load()+size > mc.maxBytes && s.lru.Len() > 0 {
		mc.evictLRU(s)
	}

	// If still over limit (other shards), skip storing
	if mc.usedBytes.Load()+size > mc.maxBytes {
		return resp
	}

	e := &entry{key: key, resp: resp, size: size}
	e.element = s.lru.PushFront(e)
	s.items[key] = e
	mc.usedBytes.Add(size)
	return resp
}

// Delete removes a single key.
func (mc *MemoryCache) Delete(key string) {
	mc.deleteIfCurrent(key, nil)
}

// deleteIfCurrent reports whether a purge may continue to the lower tiers.
func (mc *MemoryCache) deleteIfCurrent(key string, expected *CachedResponse) bool {
	s := mc.getShard(key)
	s.mu.Lock()
	defer s.mu.Unlock()

	if e, ok := s.items[key]; ok {
		if expected != nil && e.resp != expected {
			return false
		}
		mc.usedBytes.Add(-e.size)
		s.lru.Remove(e.element)
		delete(s.items, key)
	}
	return true
}

// PurgeByTag removes all entries matching any of the given tags.
func (mc *MemoryCache) PurgeByTag(tags ...string) int {
	tagSet := make(map[string]bool, len(tags))
	for _, t := range tags {
		tagSet[t] = true
	}

	count := 0
	for i := range mc.shards {
		s := &mc.shards[i]
		s.mu.Lock()
		for key, e := range s.items {
			for _, t := range e.resp.Tags {
				if tagSet[t] {
					mc.usedBytes.Add(-e.size)
					s.lru.Remove(e.element)
					delete(s.items, key)
					count++
					break
				}
			}
		}
		s.mu.Unlock()
	}
	return count
}

// PurgeAll clears the entire cache.
func (mc *MemoryCache) PurgeAll() {
	// Subtract exactly what each shard held rather than Store(0): a
	// concurrent Set on an already-purged shard must keep its accounting.
	for i := range mc.shards {
		s := &mc.shards[i]
		s.mu.Lock()
		var freed int64
		for _, e := range s.items {
			freed += e.size
		}
		s.items = make(map[string]*entry)
		// Remove elements individually rather than lru.Init(): Init()
		// resets the root without clearing detached elements' list stamps,
		// so a concurrent Get holding an element reference across the lock
		// gap (sampled LRU promotion) could MoveToFront an orphan back into
		// the fresh list without incrementing len — a phantom that
		// evictLRU later evicts, double-subtracting usedBytes and deleting
		// a live entry's key mapping via the phantom's stale key. Remove()
		// clears each element's stamp, making a racing MoveToFront a
		// harmless no-op.
		for s.lru.Len() > 0 {
			s.lru.Remove(s.lru.Front())
		}
		s.mu.Unlock()
		mc.usedBytes.Add(-freed)
	}
}

// Stats returns cache statistics.
func (mc *MemoryCache) Stats() (hits, misses, stales, usedBytes int64) {
	return mc.hits.Load(), mc.misses.Load(), mc.stales.Load(), mc.usedBytes.Load()
}

// Len returns total number of cached entries.
func (mc *MemoryCache) Len() int {
	total := 0
	for i := range mc.shards {
		s := &mc.shards[i]
		s.mu.RLock()
		total += len(s.items)
		s.mu.RUnlock()
	}
	return total
}

func (mc *MemoryCache) evictLRU(s *shard) {
	back := s.lru.Back()
	if back == nil {
		return
	}
	e := back.Value.(*entry)
	mc.usedBytes.Add(-e.size)
	s.lru.Remove(back)
	delete(s.items, e.key)
}

func (mc *MemoryCache) getShard(key string) *shard {
	return &mc.shards[shardIdx(key)]
}

func shardIdx(key string) uint8 {
	h := uint32(2166136261)
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return uint8(h)
}

// StartCleanup runs periodic eviction of expired entries.
// The goroutine exits when ctx is cancelled or Close is called.
func (mc *MemoryCache) StartCleanup(ctx context.Context, interval time.Duration) {
	mc.cleanupMu.Lock()
	if mc.cleanupCancel != nil {
		mc.cleanupCancel()
	}
	cleanupCtx, cancel := context.WithCancel(ctx)
	mc.cleanupCancel = cancel
	mc.cleanupMu.Unlock()
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-cleanupCtx.Done():
				return
			case <-ticker.C:
				mc.cleanExpired()
			}
		}
	}()
}

// Close stops the cleanup goroutine.
func (mc *MemoryCache) Close() {
	mc.cleanupMu.Lock()
	defer mc.cleanupMu.Unlock()
	if mc.cleanupCancel != nil {
		mc.cleanupCancel()
		mc.cleanupCancel = nil
	}
}

func (mc *MemoryCache) cleanExpired() {
	for i := range mc.shards {
		s := &mc.shards[i]
		s.mu.Lock()
		for key, e := range s.items {
			if e.resp.IsExpired() {
				mc.usedBytes.Add(-e.size)
				s.lru.Remove(e.element)
				delete(s.items, key)
			}
		}
		s.mu.Unlock()
	}
}
