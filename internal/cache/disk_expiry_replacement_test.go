package cache

import (
	"bytes"
	"os"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

// F73799: a foreground lookup must recheck expiry just as the sweep does.
func TestExpiredLookupKeepsDiskReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := NewEngine(t.Context(), 1<<20, t.TempDir(), 0, nil)
		dc := e.disk
		old := &CachedResponse{StatusCode: 200, Body: []byte("expired"), Created: time.Now().Add(-time.Hour), TTL: time.Minute}
		if err := dc.Set("control", old); err != nil {
			t.Fatal(err)
		}
		if _, status := e.GetByKey("control"); status != StatusMiss {
			t.Fatal(status)
		}
		if _, err := dc.Get("control"); !os.IsNotExist(err) || dc.usedBytes.Load() != 0 {
			t.Fatal("expired file not removed")
		}

		run := func(key string, replacement *CachedResponse) (*CachedResponse, error) {
			if err := dc.Set(key, old); err != nil {
				t.Fatal(err)
			}
			next := NewDiskCache(t.TempDir(), 0)
			if err := next.Set(key, replacement); err != nil {
				t.Fatal(err)
			}
			// Park the lookup at the write lock after it read the expired file.
			dc.mu.RLock()
			done := make(chan struct{})
			go func() { defer close(done); e.GetByKey(key) }()
			for dc.mu.TryRLock() {
				dc.mu.RUnlock()
				select {
				case <-done:
					dc.mu.RUnlock()
					t.Fatal("lookup did not attempt removal")
				default:
					runtime.Gosched()
				}
			}
			// Complete the same atomic replacement and byte adjustment as DiskCache.Set.
			if err := replaceCacheFile(next.path(key), dc.path(key)); err != nil {
				dc.mu.RUnlock()
				t.Fatal(err)
			}
			dc.usedBytes.Add(next.usedBytes.Load() - diskCost(int64(len(old.Serialize()))))
			dc.mu.RUnlock()
			<-done
			return dc.Get(key)
		}
		fresh := &CachedResponse{StatusCode: 200, Body: bytes.Repeat([]byte("x"), 2*diskBlockSize), Created: time.Now(), TTL: time.Minute}
		got, err := run("page", fresh)
		if err != nil {
			t.Fatalf("fresh replacement missing: %v", err)
		}
		if !bytes.Equal(got.Body, fresh.Body) || dc.usedBytes.Load() != diskCost(int64(len(fresh.Serialize()))) {
			t.Fatal("wrong replacement or disk usage")
		}
	})
}
