package cache

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

func replacementEngine(t *testing.T, dir string) *Engine {
	t.Helper()
	return NewEngine(t.Context(), 1<<20, dir, 0, &logger.Logger{Logger: slog.New(slog.DiscardHandler)})
}

func replacementPut(e *Engine, key, body string) {
	e.SetByKey(key, &CachedResponse{StatusCode: 200, Body: []byte(body), Created: time.Now(), TTL: time.Hour})
}

func drainReplacementWrites(e *Engine) {
	for range cap(e.writeSem) {
		e.writeSem <- struct{}{}
	}
	for range cap(e.writeSem) {
		<-e.writeSem
	}
}

func replacementRead(t *testing.T, e *Engine, key, wantL1 string) string {
	t.Helper()
	drainReplacementWrites(e)
	v, _ := e.memory.Get(key)
	if v == nil || string(v.Body) != wantL1 {
		t.Fatalf("expected %q in L1, got %v", wantL1, v)
	}
	e.memory.Delete(key)
	v, _ = e.GetByKey(key)
	if v == nil {
		return "MISS"
	}
	return string(v.Body)
}

type rejectingRedis struct {
	*syncRedisStub
	reject bool
	failed bool
}

func (r *rejectingRedis) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	if r.reject {
		r.failed = true
		return errors.New("replacement rejected")
	}
	return r.syncRedisStub.Set(ctx, key, value, ttl)
}

// F73796: a rejected SET leaves the previous value readable in Redis.
func TestRedisRejectedReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := replacementEngine(t, "")
		r := &rejectingRedis{syncRedisStub: newSyncRedisStub()}
		e.SetRedis(&RedisCache{client: r, prefix: "uwas"})
		replacementPut(e, "page", "old")
		if replacementRead(t, e, "page", "old") != "old" {
			t.Fatal("redis control")
		}
		r.reject = true
		replacementPut(e, "page", "new")
		got := replacementRead(t, e, "page", "new")
		if !r.failed {
			t.Fatal("write did not fail")
		}
		if got == "old" {
			t.Fatal("rejected Redis replacement restored old page")
		}
	})
}

// F73797: simulate a temporary outage by moving the cache directory aside.
func TestDiskUnavailableDuringReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cache")
		e := replacementEngine(t, dir)
		replacementPut(e, "page", "old")
		if replacementRead(t, e, "page", "old") != "old" {
			t.Fatal("disk control")
		}
		if err := os.Rename(dir, dir+".offline"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir, nil, 0600); err != nil {
			t.Fatal(err)
		}
		replacementPut(e, "page", "new")
		drainReplacementWrites(e)
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir+".offline", dir); err != nil {
			t.Fatal(err)
		}
		got := replacementRead(t, e, "page", "new")
		if got == "old" {
			t.Fatal("restored disk served obsolete page")
		}
	})
}

// F73798: all slots are held by other keys, so there is no worker for page.
func TestReplacementWhenOtherKeysFillWriteSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := replacementEngine(t, t.TempDir())
		replacementPut(e, "page", "old")
		if replacementRead(t, e, "page", "old") != "old" {
			t.Fatal("disk control")
		}
		e.disk.mu.Lock()
		for i := range cap(e.writeSem) {
			replacementPut(e, strconv.Itoa(i), "other")
		}
		if len(e.writeSem) != cap(e.writeSem) {
			e.disk.mu.Unlock()
			t.Fatal("slots not full")
		}
		replacementPut(e, "page", "new")
		e.disk.mu.Unlock()
		got := replacementRead(t, e, "page", "new")
		if got == "old" {
			t.Fatal("busy disk restored obsolete page")
		}
	})
}
