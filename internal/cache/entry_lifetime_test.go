package cache

import (
	"context"
	"math"
	"testing"
	"testing/synctest"
	"time"
)

type lifetimeRecorder struct {
	RedisClient
	sent chan time.Duration
}

func (r lifetimeRecorder) Set(_ context.Context, _, _ string, ttl time.Duration) error {
	r.sent <- ttl
	return nil
}

func TestCacheLifetimeOverflow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &CachedResponse{Created: time.Now(), TTL: time.Hour, GraceTTL: 9223372036 * time.Second}
		if !r.IsFresh() || r.IsExpired() {
			t.Error("fresh entry incorrectly expired")
		}
		e := NewEngine(t.Context(), 1<<20, "", 0, nil)
		sent := make(chan time.Duration)
		e.SetRedis(&RedisCache{client: lifetimeRecorder{sent: sent}})
		if !e.SetByKey("k", r) {
			t.Fatal("not stored")
		}
		if ttl := <-sent; ttl != math.MaxInt64 {
			t.Errorf("Redis lifetime = %v, want maximum duration", ttl)
		}
		stale := *r
		stale.Created = stale.Created.Add(-time.Hour)
		if !stale.IsStale() || stale.IsExpired() {
			t.Error("entry lost grace period")
		}
	})
}
