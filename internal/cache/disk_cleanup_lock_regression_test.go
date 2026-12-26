//go:build unix

package cache

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func diskEntry(body string, age time.Duration) *CachedResponse {
	return &CachedResponse{StatusCode: 200, Body: []byte(body), Created: time.Now().Add(-age), TTL: time.Minute}
}

// F72987: the cleanup sweep read every cached file while holding the lock that
// lookups take, so a large disk cache answered nothing for seconds at a time.
// A FIFO named like an entry keeps the sweep inside its read.
func TestDiskCleanupDoesNotBlockLookups(t *testing.T) {
	dc := NewDiskCache(t.TempDir(), 1<<30)
	if err := dc.Set("live", diskEntry("live", 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := dc.Get("live"); err != nil {
		t.Fatal(err)
	}
	t.Log("CONTROL OK")
	fifo := filepath.Join(dc.baseDir, "00.cache")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip(err)
	}
	swept := make(chan struct{})
	go func() { dc.cleanExpired(); close(swept) }()
	// Opening the write end succeeds once the sweep has the read end open.
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() { _, err := dc.Get("live"); got <- err }()
	blocked := false
	select {
	case err := <-got:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		blocked = true
	}
	os.Remove(fifo)
	w.Close()
	<-swept
	t.Logf("EXPECTED: lookup answered during the sweep\nACTUAL: blocked=%v", blocked)
	if blocked {
		t.Fatal("F72987: PROBLEM CONFIRMED")
	}
	t.Log("F72987: PROBLEM NOT REPRODUCED")
}

// An entry replaced between the sweep's read and its removal survives, and the
// accounting matches the files left. The held read lock parks the sweep at the
// removal; TryRLock failing says that it waits there.
func TestDiskCleanupKeepsEntryReplacedMeanwhile(t *testing.T) {
	dc := NewDiskCache(t.TempDir(), 1<<30)
	// The sweep goes by path: the entry it reaches first is the one replaced.
	replaced, gone := "a", "b"
	if dc.path(replaced) > dc.path(gone) {
		replaced, gone = gone, replaced
	}
	for _, k := range []string{replaced, gone} {
		if err := dc.Set(k, diskEntry("old", time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	fresh := NewDiskCache(t.TempDir(), 1<<30)
	big := string(make([]byte, 3*diskBlockSize))
	if err := fresh.Set(replaced, diskEntry(big, 0)); err != nil {
		t.Fatal(err)
	}

	dc.mu.RLock()
	swept := make(chan struct{})
	go func() { dc.cleanExpired(); close(swept) }()
	for end := time.Now().Add(20 * time.Second); dc.mu.TryRLock(); time.Sleep(time.Millisecond) {
		dc.mu.RUnlock()
		if time.Now().After(end) {
			t.Fatal("the sweep never reached a removal")
		}
	}
	// What a Set does at this point.
	old, _ := os.Stat(dc.path(replaced))
	if err := os.Rename(fresh.path(replaced), dc.path(replaced)); err != nil {
		t.Fatal(err)
	}
	now, _ := os.Stat(dc.path(replaced))
	dc.usedBytes.Add(diskCost(now.Size()) - diskCost(old.Size()))
	dc.mu.RUnlock()
	<-swept

	if resp, err := dc.Get(replaced); err != nil || len(resp.Body) != len(big) {
		t.Errorf("the fresh entry was removed: %v", err)
	}
	if _, err := dc.Get(gone); !os.IsNotExist(err) {
		t.Errorf("expired entry left: %v", err)
	}
	if got := dc.usedBytes.Load(); got != diskCost(now.Size()) {
		t.Errorf("usedBytes = %d, want %d", got, diskCost(now.Size()))
	}
}
