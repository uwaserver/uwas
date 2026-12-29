//go:build unix

package cache

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

// F73800: one protected directory must not keep deleted entries charged.
func TestPartialPurgeReclaimsDeletedBlocks(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dc := NewDiskCache(t.TempDir(), 2*diskBlockSize)
	put := func(key string) {
		t.Helper()
		if err := dc.Set(key, diskBaseDirEntry()); err != nil {
			t.Fatal(err)
		}
	}
	put("control")
	if err := dc.PurgeAll(); err != nil || dc.usedBytes.Load() != 0 {
		t.Fatal("normal purge", err)
	}
	put("held")
	put("free")
	dir := filepath.Dir(dc.path("held"))
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0750) })
	if err := dc.PurgeAll(); !os.IsPermission(err) {
		t.Fatalf("expected partial purge error, got %v", err)
	}
	if _, err := dc.Get("held"); err != nil {
		t.Fatal("protected file missing", err)
	}
	if _, err := dc.Get("free"); !os.IsNotExist(err) {
		t.Fatal("writable file not removed", err)
	}
	used := dc.usedBytes.Load()
	put("refill")
	_, err := dc.Get("refill")
	if used != diskBlockSize || err != nil {
		t.Fatalf("remaining charge = %d, want %d, refill error = %v", used, diskBlockSize, err)
	}
}

// F73804: a skipped oversized write must report an obsolete file it cannot remove.
func TestOversizeReplacementOnUnavailableDisk(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	synctest.Test(t, func(t *testing.T) {
		e := replacementEngine(t, t.TempDir())
		e.disk.maxBytes = diskBlockSize
		large := strings.Repeat("x", 2*diskBlockSize)
		run := func(mode os.FileMode) string {
			t.Helper()
			replacementPut(e, "page", "old")
			if replacementRead(t, e, "page", "old") != "old" {
				t.Fatal("old response not on disk")
			}
			dir := filepath.Dir(e.disk.path("page"))
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(dir, 0750)
			replacementPut(e, "page", large)
			drainReplacementWrites(e)
			if err := os.Chmod(dir, 0750); err != nil {
				t.Fatal(err)
			}
			if mode != 0750 {
				if v, err := e.disk.Get("page"); err != nil || string(v.Body) != "old" {
					t.Fatal("fixture did not retain old file", err)
				}
			}
			return replacementRead(t, e, "page", large)
		}
		if run(0750) != "MISS" {
			t.Fatal("writable disk retained old response")
		}
		readOnly := run(0555)
		unavailable := run(0)
		if readOnly != "MISS" || unavailable != "MISS" {
			t.Fatalf("read-only = %q, inaccessible = %q, want two misses", readOnly, unavailable)
		}
	})
}
