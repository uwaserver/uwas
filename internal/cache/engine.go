package cache

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// Engine is the main cache interface combining L1 memory + L2 disk + L3 Redis.
type Engine struct {
	memory   *MemoryCache
	disk     *DiskCache
	redis    *RedisCache
	logger   *logger.Logger
	varyKeys []string      // precomputed: ["Accept-Encoding", ...configuredVaryHeaders]
	writeSem chan struct{} // bounds concurrent L2/L3 writes
	writes   [shardCount]tierWrites
	// varyByQuery mirrors global.cache.vary_by_query. It defaults to true —
	// the key has always included the query string — so an operator has to
	// ask for the collapse explicitly.
	varyByQuery bool
	siteKey     func(host string) string // see SetSiteKey

	// Tier writes (L2/L3 copies, promotions into L1) run after the response
	// was read or stored; a purge in between let them put the purged entry
	// back, and the next request served it (F67900). purgeGen changes at the
	// start and end of every purge and purging counts the ones running; a
	// write goes ahead only, under purgeMu, if neither moved since it was
	// queued (see writeIfCurrent).
	purgeMu  sync.RWMutex
	purgeGen atomic.Uint64
	purging  int
}

// beginPurge marks a purge as running; every write queued before it, or
// while it runs, is dropped. Writes already under way finish first, so the
// purge sees what they wrote.
func (e *Engine) beginPurge() {
	e.purgeMu.Lock()
	e.beginPurgeLocked()
	e.purgeMu.Unlock()
}

func (e *Engine) beginPurgeLocked() {
	e.purgeGen.Add(1)
	e.purging++
}

func (e *Engine) endPurge() {
	e.purgeMu.Lock()
	e.purging--
	e.purgeGen.Add(1)
	e.purgeMu.Unlock()
}

// writeIfCurrent runs write unless a purge began after gen was read.
func (e *Engine) writeIfCurrent(gen uint64, write func()) {
	e.purgeMu.RLock()
	defer e.purgeMu.RUnlock()
	if e.purging == 0 && e.purgeGen.Load() == gen {
		write()
	}
}

// SetVaryHeaders precomput the full vary-key list (Accept-Encoding + caller
// headers).  Call once at config load; the slice is reused on every request
// with zero per-request allocation.
func (e *Engine) SetVaryHeaders(headers []string) {
	keys := make([]string, 0, len(headers)+1)
	keys = append(keys, "Accept-Encoding")
	keys = append(keys, headers...)
	e.varyKeys = keys
}

// SetSiteKey sets the function that names the site a Host belongs to when the
// Host without its port belongs to another one ("" otherwise). Keys drop the
// port, so a site on "shop.test:8443" and the one on "shop.test" served each
// other's pages and fragments (F73197). Call once, before serving.
func (e *Engine) SetSiteKey(fn func(host string) string) { e.siteKey = fn }

// sitePart is what a key for host carries beyond the port-less host.
func (e *Engine) sitePart(host string) string {
	if e.siteKey == nil {
		return ""
	}
	if site := e.siteKey(host); site != "" {
		return "|site:" + site
	}
	return ""
}

// SetVaryByQuery controls whether the query string is part of the cache key.
//
// global.cache.vary_by_query was dead configuration: GenerateKey always
// folded the query in and nothing read the field, so an operator could not
// collapse /page?utm_source=a and /page?utm_source=b onto one entry however
// they set it.
func (e *Engine) SetVaryByQuery(vary bool) {
	e.varyByQuery = vary
}

// NewEngine creates a cache engine with memory and optional disk backing.
// The ctx parameter controls the lifetime of background cleanup goroutines.
func NewEngine(ctx context.Context, memoryLimit int64, diskPath string, diskLimit int64, log *logger.Logger) *Engine {
	e := &Engine{
		memory:      NewMemoryCache(memoryLimit),
		logger:      log,
		varyKeys:    []string{"Accept-Encoding"}, // default; extended via SetVaryHeaders
		writeSem:    make(chan struct{}, maxConcurrentWrites),
		varyByQuery: true,
	}

	if diskPath != "" {
		e.disk = NewDiskCache(diskPath, diskLimit)
		e.disk.StartCleanup(ctx, 10*time.Minute)
	}

	// Start periodic cleanup every 5 minutes
	e.memory.StartCleanup(ctx, 5*time.Minute)

	return e
}

// Key computes the cache key for a request.  Callers that need to look up
// and store a response (the normal cache miss → handler → cache set path)
// should call this once and pass the result to GetByKey / SetByKey to avoid
// recomputing the key (and reallocating the vary slice) a second time.
func (e *Engine) Key(r *http.Request) string {
	return e.key(r)
}

func (e *Engine) key(r *http.Request) string {
	site := e.sitePart(r.Host)
	if !e.varyByQuery {
		return GenerateKeyWithoutQuery(r, e.varyKeys) + site
	}
	return GenerateKey(r, e.varyKeys) + site
}

// Get looks up a cache entry: L1 (memory) → L2 (disk) → L3 (Redis) → miss.
func (e *Engine) Get(r *http.Request) (*CachedResponse, string) {
	return e.GetByKey(e.key(r))
}

func (e *Engine) Set(r *http.Request, resp *CachedResponse) {
	e.SetByKey(e.key(r), resp)
}

// GetByKey looks up a cache entry by explicit key (for ESI fragments).
func (e *Engine) GetByKey(key string) (*CachedResponse, string) {
	resp, status := e.memory.Get(key)
	if resp != nil {
		return resp, status
	}
	gen := e.purgeGen.Load()
	q := &e.writes[shardIdx(key)]
	if e.disk != nil {
		resp, err := e.disk.Get(key)
		if err == nil && resp != nil && q.readable(tierKey{key: key}, resp.Created) {
			if resp.IsFresh() || resp.IsStale() {
				e.writeIfCurrent(gen, func() { resp = e.memory.set(key, resp, true, nil) })
				if resp.IsFresh() {
					return resp, StatusHit
				}
				return resp, StatusStale
			}
			e.disk.removeIfDead(e.disk.path(key))
		}
	}
	if e.redis != nil {
		resp, err := e.redis.Get(key)
		if err == nil && resp != nil && q.readable(tierKey{key: key, redis: true}, resp.Created) {
			if resp.IsFresh() || resp.IsStale() {
				e.writeIfCurrent(gen, func() { resp = e.store(key, resp, gen, redisPromotion, nil) })
				if resp.IsFresh() {
					return resp, StatusHit
				}
				return resp, StatusStale
			}
		}
	}
	return nil, StatusMiss
}

// BeginRefresh returns the stale entry and a writer bound to this read.
// A purge invalidates the writer, even if the key is empty again by the
// time the origin answers. A concurrent fill wins under the L1 shard lock.
// As with SetByKey, false means the response has an unsupported Vary.
func (e *Engine) BeginRefresh(key string) (*CachedResponse, func(*CachedResponse) bool) {
	gen := e.purgeGen.Load()
	stale, status := e.GetByKey(key)
	if status != StatusStale {
		return nil, nil
	}
	return stale, func(resp *CachedResponse) bool {
		if !e.varyCoveredByKey(resp.Headers) {
			return false
		}
		e.writeIfCurrent(gen, func() {
			e.store(key, resp, gen, refreshWrite, stale)
		})
		return true
	}
}

// SetByKey stores resp under an explicit key. It reports false, storing nothing and leaving
// an older entry in place, when resp varies on a header the key does not cover.
func (e *Engine) SetByKey(key string, resp *CachedResponse) bool {
	// The key only distinguishes the headers in varyKeys. A response that
	// varies on anything else (Origin, Accept-Language, User-Agent, ...)
	// would be served to requests carrying a different value of that header.
	if !e.varyCoveredByKey(resp.Headers) {
		return false
	}
	gen := e.purgeGen.Load() // before the L1 store a purge may then remove
	e.store(key, resp, gen, originWrite, nil)
	return true
}

type writeSource uint8

const (
	originWrite writeSource = iota
	refreshWrite
	redisPromotion
)

type tierKey struct {
	key   string
	redis bool
}

type tierWrites struct {
	mu          sync.Mutex
	pending     map[tierKey]func() bool
	failed      map[tierKey]time.Time
	failedBytes int
	cutoff      time.Time
}

// A failed or skipped replacement leaves the old file or Redis value
// readable. Remember the failure even when the new L1 entry is evicted.
// A later successful write clears it. A newer external fill is also usable.
func (q *tierWrites) readable(k tierKey, created time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return created.After(q.cutoff) && created.After(q.failed[k])
}

// Bound retained keys during a long outage. On overflow, reject older
// copies in this shard instead of forgetting which ones are obsolete.
func (q *tierWrites) recordLocked(k tierKey, ok bool) {
	const budget = 16 << 10
	cost := len(k.key) + 64
	_, exists := q.failed[k]
	if ok {
		if exists {
			delete(q.failed, k)
			q.failedBytes -= cost
		}
		return
	}
	now := time.Now()
	if !exists {
		if q.failedBytes+cost > budget {
			clear(q.failed)
			q.failedBytes = 0
			q.cutoff = now
			return
		}
		if q.failed == nil {
			q.failed = make(map[tierKey]time.Time)
		}
		q.failedBytes += cost
	}
	q.failed[k] = now
}

// Publish to memory and enqueue the copies in the same order. No shard
// lock is held during disk or Redis I/O.
func (e *Engine) store(key string, resp *CachedResponse, gen uint64, source writeSource, expected *CachedResponse) *CachedResponse {
	if e.disk == nil && e.redis == nil {
		return e.memory.set(key, resp, source != originWrite, expected)
	}
	q := &e.writes[shardIdx(key)]
	q.mu.Lock()
	defer q.mu.Unlock()
	if current := e.memory.set(key, resp, source != originWrite, expected); current != resp {
		return current
	}
	if e.disk != nil {
		e.enqueueLocked(q, tierKey{key: key}, gen, func() bool {
			err := e.disk.Set(key, resp)
			if err != nil && source != redisPromotion {
				e.logger.Warn("disk cache write failed", "key", key, "error", err)
			}
			return err == nil
		})
	}
	if e.redis != nil && source != redisPromotion {
		e.enqueueLocked(q, tierKey{key: key, redis: true}, gen, func() bool {
			err := e.redis.Set(key, resp, resp.lifetime())
			if err != nil && !errors.Is(err, errRedisDown) {
				e.logger.Warn("redis cache write failed", "key", key, "error", err)
			}
			return err == nil
		})
	}
	return resp
}

// A running worker owns its slot until its latest replacement is written.
// A nil pending function means the worker has no successor yet.
func (e *Engine) enqueueLocked(q *tierWrites, k tierKey, gen uint64, store func() bool) {
	write := func() bool {
		ok := false
		e.writeIfCurrent(gen, func() { ok = store() })
		return ok
	}
	if _, active := q.pending[k]; active {
		q.pending[k] = write
		return
	}
	select {
	case e.writeSem <- struct{}{}:
	default:
		q.recordLocked(k, false)
		return
	}
	if q.pending == nil {
		q.pending = make(map[tierKey]func() bool)
	}
	q.pending[k] = nil
	go func() {
		for {
			ok := write()
			q.mu.Lock()
			q.recordLocked(k, ok)
			write = q.pending[k]
			if write == nil {
				delete(q.pending, k)
				<-e.writeSem
				q.mu.Unlock()
				return
			}
			q.pending[k] = nil
			q.mu.Unlock()
		}
	}()
}

// varyCoveredByKey reports whether every header named in the response's Vary
// is part of the cache key.
func (e *Engine) varyCoveredByKey(h http.Header) bool {
	for _, value := range h.Values("Vary") {
		for _, name := range strings.Split(value, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			keyed := false
			for _, k := range e.varyKeys {
				if strings.EqualFold(name, k) {
					keyed = true
					break
				}
			}
			if !keyed {
				return false
			}
		}
	}
	return true
}

// PurgeKey removes one entry from every tier.
//
// Used when a background revalidation finds the resource is no longer
// cacheable: keeping the stale copy until its grace window runs out would
// serve content the origin has just declined to have cached.
func (e *Engine) PurgeKey(key string) {
	e.PurgeKeyIfCurrent(key, nil)
}

// PurgeKeyIfCurrent skips a failed refresh's purge if L1 now holds a
// replacement. A nil expected entry requests an unconditional purge.
func (e *Engine) PurgeKeyIfCurrent(key string, expected *CachedResponse) {
	// Exclude promotions until the purge is registered. A skipped purge
	// must not discard the replacement's pending disk or Redis writes.
	e.purgeMu.Lock()
	if !e.memory.deleteIfCurrent(key, expected) {
		e.purgeMu.Unlock()
		return
	}
	e.beginPurgeLocked()
	e.purgeMu.Unlock()
	defer e.endPurge()
	if e.disk != nil {
		e.disk.Delete(key)
	}
	if e.redis != nil {
		_ = e.redis.Delete(key)
	}
}

// PurgeByTag is PurgeTags for callers that cannot act on a failure; it is logged.
func (e *Engine) PurgeByTag(tags ...string) int {
	count, _ := e.PurgeTags(tags...)
	return count
}

// PurgeTags removes entries matching tags from L1, L2, and L3 and returns how
// many L1 and L2 held. The error says that Redis may still hold, and go on
// serving, some of them (F73531).
func (e *Engine) PurgeTags(tags ...string) (int, error) {
	e.beginPurge()
	defer e.endPurge()
	count := e.memory.PurgeByTag(tags...)
	if e.disk != nil {
		count += e.disk.PurgeByTag(tags...)
	}
	var redisErr error
	if e.redis != nil {
		for _, tag := range tags {
			if err := e.redis.PurgeByTag(tag); err != nil {
				e.logger.Warn("redis PurgeByTag failed", "tag", tag, "error", err)
				redisErr = fmt.Errorf("redis cache: %w", err)
			}
		}
	}
	return count, redisErr
}

// PurgeAll clears all caches. A tier that fails does not keep the others from
// being purged; its error is returned, because entries it still holds go on
// being served (F73005).
func (e *Engine) PurgeAll() error {
	e.beginPurge()
	defer e.endPurge()
	e.memory.PurgeAll()
	var diskErr, redisErr error
	if e.disk != nil {
		if err := e.disk.PurgeAll(); err != nil {
			diskErr = fmt.Errorf("disk cache: %w", err)
		}
	}
	if e.redis != nil {
		// Delete the keys — NOT Close(): closing only drops the connection
		// (which auto-reconnects), leaving every cached entry intact so the
		// purge would silently do nothing and stale content would be served.
		if err := e.redis.PurgeAll(); err != nil {
			redisErr = fmt.Errorf("redis cache: %w", err)
		}
	}
	return errors.Join(diskErr, redisErr)
}

// SetRedis attaches a Redis cache to the engine.
func (e *Engine) SetRedis(redis *RedisCache) {
	e.redis = redis
}

// Stats returns cache statistics.
func (e *Engine) Stats() map[string]int64 {
	hits, misses, stales, usedBytes := e.memory.Stats()
	return map[string]int64{
		"hits":       hits,
		"misses":     misses,
		"stales":     stales,
		"used_bytes": usedBytes,
		"entries":    int64(e.memory.Len()),
	}
}

// IsCacheable checks if a response should be cached.
func IsCacheable(r *http.Request, statusCode int, headers http.Header) bool {
	// Only cache GET/HEAD
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}

	// Never share responses to credentialed requests
	if r.Header.Get("Authorization") != "" {
		return false
	}

	// Only cache specific status codes
	switch statusCode {
	case 200, 301, 404:
	default:
		return false
	}

	return sharedCacheableHeaders(headers)
}

// sharedCacheableHeaders reports whether a response's headers allow it into
// the shared cache. ESI fragments are held to the same rule (F3401).
func sharedCacheableHeaders(headers http.Header) bool {
	// The cache key varies only on Accept-Encoding + configured headers;
	// a response that declares Vary on anything session-shaped (or on
	// everything) cannot be keyed correctly, so don't cache it.
	for _, value := range headers.Values("Vary") {
		for _, name := range strings.Split(value, ",") {
			name = strings.TrimSpace(name)
			if name == "*" || strings.EqualFold(name, "Cookie") || strings.EqualFold(name, "Authorization") {
				return false
			}
		}
	}

	// Don't cache if Set-Cookie present
	if len(headers.Values("Set-Cookie")) > 0 {
		return false
	}

	// Don't cache if Cache-Control: no-store or private. Directives are
	// case-insensitive and may be split across several header lines.
	cc := strings.ToLower(strings.Join(headers.Values("Cache-Control"), ","))
	if strings.Contains(cc, "no-store") || strings.Contains(cc, "private") {
		return false
	}

	return true
}

// ShouldBypass checks if the request should bypass the cache.
func ShouldBypass(r *http.Request) bool {
	// POST, PUT, DELETE always bypass
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return true
	}

	// Never cache .php requests — PHP output is dynamic
	if strings.HasSuffix(r.URL.Path, ".php") {
		return true
	}

	// A client's Cache-Control: no-cache / Pragma: no-cache is deliberately
	// not honoured (nginx does not honour it by default either). It used to
	// send the request straight to the backend, so a flood carrying that one
	// header bypassed the cache entirely and landed every request on the
	// origin. Content is refreshed by TTL, revalidation and purges instead.
	return false
}

// CapTTL bounds a cache entry's lifetime by the origin's own freshness
// lifetime: s-maxage, or failing that max-age, from the response's
// Cache-Control. Previously the domain TTL always won, so a page the origin
// declared fresh for 5 minutes was served for an hour.
//
// Only a positive lifetime caps the TTL. max-age=0 and no-cache leave it
// alone: honouring them would stop caching the many origins that send them by
// default on static assets, and the operator's domain TTL is the explicit
// decision for those.
func CapTTL(ttl time.Duration, headers http.Header) time.Duration {
	if origin, ok := originMaxAge(strings.Join(headers.Values("Cache-Control"), ",")); ok && origin > 0 && origin < ttl {
		return origin
	}
	return ttl
}

// maxFreshnessSecs is the largest whole-second value convertible to a
// time.Duration without overflowing int64 nanoseconds (MaxInt64 / 1e9).
// Beyond it, secs*time.Second wraps and could land on a small positive
// duration that CapTTL's origin > 0 check would accept as a freshness cap.
const maxFreshnessSecs = int64(^uint64(0)>>1) / int64(time.Second)

// originMaxAge returns s-maxage if present, else max-age.
func originMaxAge(cc string) (time.Duration, bool) {
	var maxAge, sMaxAge time.Duration
	var hasMaxAge, hasSMaxAge bool
	for _, directive := range strings.Split(cc, ",") {
		name, value, found := strings.Cut(strings.TrimSpace(directive), "=")
		if !found {
			continue
		}
		secs, err := strconv.Atoi(strings.Trim(strings.TrimSpace(value), `"`))
		if err != nil || secs < 0 || int64(secs) > maxFreshnessSecs {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "s-maxage":
			sMaxAge, hasSMaxAge = time.Duration(secs)*time.Second, true
		case "max-age":
			maxAge, hasMaxAge = time.Duration(secs)*time.Second, true
		}
	}
	if hasSMaxAge {
		return sMaxAge, true
	}
	return maxAge, hasMaxAge
}
