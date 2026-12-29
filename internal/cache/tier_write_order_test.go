package cache

import (
	"context"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type delayedFirstRedis struct {
	*gatedRedis
	first   atomic.Bool
	release chan struct{}
}

func (r *delayedFirstRedis) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	if !r.first.Swap(true) {
		<-r.release
	}
	return r.gatedRedis.Set(ctx, key, value, ttl)
}

func TestRedisWriteOrderAfterEviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := func(delay bool, n int) string {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e := NewEngine(ctx, 1<<20, "", 0, nil)
			rc := &delayedFirstRedis{gatedRedis: newGatedRedis(), release: make(chan struct{})}
			e.SetRedis(&RedisCache{client: rc})
			put := func(body string) {
				e.SetByKey("page", &CachedResponse{StatusCode: 200, Body: []byte(body), Created: time.Now(), TTL: time.Hour})
			}
			if !delay {
				close(rc.release)
			}
			put("old")
			synctest.Wait()
			if !rc.first.Load() {
				t.Fatal("first write did not start")
			}
			for i := 1; i < n; i++ {
				put("intermediate")
			}
			put("new")
			synctest.Wait()
			if delay {
				close(rc.release)
			}
			synctest.Wait()
			if l1, _ := e.memory.Get("page"); l1 == nil || string(l1.Body) != "new" {
				t.Fatal("replacement missing in memory")
			}
			e.memory.Delete("page")
			v, _ := e.GetByKey("page")
			if v == nil {
				t.Fatal("Redis miss")
			}
			return string(v.Body)
		}
		if run(false, 1) != "new" {
			t.Fatal("sequential writes")
		}
		got := run(true, 1)
		if got != "new" {
			t.Fatalf("after L1 eviction Redis returned %q, want new", got)
		}
	})
}

func TestDiskReplacementWithFullWriteSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e := NewEngine(ctx, 1<<20, t.TempDir(), 0, nil)
		drain := func() {
			for range cap(e.writeSem) {
				e.writeSem <- struct{}{}
			}
			for range cap(e.writeSem) {
				<-e.writeSem
			}
		}
		put := func(key, body string) {
			e.SetByKey(key, &CachedResponse{StatusCode: 200, Body: []byte(body), Created: time.Now(), TTL: time.Hour})
		}
		run := func(key string, slots int) string {
			e.disk.mu.Lock()
			put(key, "old")
			for i := 1; i < slots; i++ {
				put(strconv.Itoa(i), "other")
			}
			if len(e.writeSem) != slots {
				e.disk.mu.Unlock()
				t.Fatal("unexpected queued writes")
			}
			if slots == 1 {
				e.disk.mu.Unlock()
				drain()
			}
			put(key, "new")
			if slots != 1 {
				e.disk.mu.Unlock()
			}
			drain()
			if l1, _ := e.memory.Get(key); l1 == nil || string(l1.Body) != "new" {
				t.Fatal("replacement missing in memory")
			}
			e.memory.Delete(key)
			v, _ := e.GetByKey(key)
			if v == nil {
				t.Fatal("disk miss")
			}
			return string(v.Body)
		}
		if run("control", 1) != "new" {
			t.Fatal("sequential disk writes")
		}
		got := run("page", maxConcurrentWrites)
		if got != "new" {
			t.Fatalf("after L1 eviction disk returned %q, want new", got)
		}
	})
}
