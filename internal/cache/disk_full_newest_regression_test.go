package cache

import (
	"bytes"
	"testing"
	"time"
)

// F72911: a response too big for what is left of the disk limit was skipped but
// the older one it replaces stayed, and was served again once the newer one left
// memory (RFC 9111 section 4: the most recent response must be used).
func TestDiskSetOverLimitDropsOlderEntry(t *testing.T) {
	dc := NewDiskCache(t.TempDir(), 2*diskBlockSize)
	entry := func(n int) *CachedResponse {
		return &CachedResponse{StatusCode: 200, Body: bytes.Repeat([]byte("x"), n), Created: time.Now(), TTL: time.Hour}
	}
	for _, k := range []string{"k", "other"} {
		if err := dc.Set(k, entry(100)); err != nil {
			t.Fatal(err)
		}
	}
	if err := dc.Set("k", entry(9000)); err != nil {
		t.Fatal(err)
	}
	if got, err := dc.Get("k"); err == nil {
		t.Errorf("the older response (%d bytes) is still stored", len(got.Body))
	}
	if _, err := dc.Get("other"); err != nil {
		t.Errorf("another entry was dropped: %v", err)
	}
	if used := dc.usedBytes.Load(); used != diskBlockSize {
		t.Errorf("used bytes = %d, want %d", used, diskBlockSize)
	}
}
