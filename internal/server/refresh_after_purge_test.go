package server

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/metrics"
)

// F73793: a successful refresh must not undo a purge or replace a newer fill.
func TestSuccessfulRefreshAfterPurge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := &Server{cache: cache.NewEngine(ctx, 1<<20, "", 0, nil), metrics: metrics.New()}
		d := config.Domain{Host: "rollout.test", Type: "redirect", Redirect: config.RedirectConfig{Target: "https://old.test/"}, Cache: config.DomainCache{Enabled: true, TTL: 3600}}
		tags := cacheTagsFor(&d, d.Host)
		run := func(key string, change func(string)) string {
			s.pruneDomainStats([]config.Domain{d})
			gate := refreshDeadlineGate{ctx, make(chan struct{})}
			s.ctx = gate
			s.cache.SetByKey(key, &cache.CachedResponse{StatusCode: 200, Body: []byte("stale"), Created: time.Now().Add(-2 * time.Minute), TTL: time.Minute, GraceTTL: time.Hour, Tags: tags})
			s.scheduleRevalidate(&d, staleJob{key: key, host: d.Host, path: "/", method: "GET", ttl: time.Hour, tags: tags})
			synctest.Wait()
			if s.revalActive.Load() != 1 {
				t.Fatal("refresh not waiting")
			}
			if change != nil {
				change(key)
			}
			close(gate.release)
			synctest.Wait()
			if s.revalActive.Load() != 0 {
				t.Fatal("refresh did not finish")
			}
			v, _ := s.cache.GetByKey(key)
			if v == nil {
				return "MISS"
			}
			if v.StatusCode == 301 {
				return v.Headers.Get("Location")
			}
			return string(v.Body)
		}
		replace := func(key string) {
			s.cache.SetByKey(key, &cache.CachedResponse{StatusCode: 200, Body: []byte("new"), Created: time.Now(), TTL: time.Hour, Tags: tags})
		}
		reload := func(key string) {
			next := d
			next.Redirect.Target = "https://new.test/"
			s.pruneDomainStats([]config.Domain{next})
			if v, _ := s.cache.GetByKey(key); v != nil {
				t.Fatal("reload did not purge old entry")
			}
		}
		if got := run("control", nil); got != d.Redirect.Target {
			t.Fatalf("ordinary refresh = %q", got)
		}
		removed := run("removed", reload)
		refilled := run("refilled", func(k string) { s.cache.PurgeKey(k); replace(k) })
		newer := run("newer", replace)
		if removed != "MISS" || refilled != "new" || newer != "new" {
			t.Fatalf("reload=%q purge and refill=%q replacement=%q", removed, refilled, newer)
		}
	})
}
