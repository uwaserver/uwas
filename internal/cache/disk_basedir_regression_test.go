package cache

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func diskBaseDirEntry() *CachedResponse {
	return &CachedResponse{StatusCode: 200, Headers: http.Header{}, Body: []byte("x"), Created: time.Now(), TTL: time.Hour, Tags: []string{"site:a.test"}}
}

// F72869: with disk_path a symlink, the directory walks saw only the link, so a
// purge by tag removed nothing and the purged page was served again.
func TestDiskCacheSymlinkedBaseDir(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "cache")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dc := NewDiskCache(link, 0)
	if err := dc.Set("k", diskBaseDirEntry()); err != nil {
		t.Fatal(err)
	}
	if got := NewDiskCache(link, 0).usedBytes.Load(); got != diskBlockSize {
		t.Errorf("usedBytes after a restart = %d, want %d", got, diskBlockSize)
	}
	if n := dc.PurgeByTag("site:a.test"); n != 1 {
		t.Errorf("PurgeByTag = %d, want 1", n)
	}
	if _, err := dc.Get("k"); err == nil {
		t.Error("purged entry is still served")
	}
	if err := dc.PurgeAll(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("PurgeAll removed the operator's symlink: %v %v", fi, err)
	}
}

// F72871: PurgeAll removed the cache directory itself, which fails when its
// parent is not writable (or it is a mount point); the files were gone but the
// old size stayed charged, and a cache that had been full stored nothing more.
func TestDiskCachePurgeAllUnwritableParent(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	parent := t.TempDir()
	dc := NewDiskCache(filepath.Join(parent, "cache"), diskBlockSize)
	if err := dc.Set("old", diskBaseDirEntry()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(parent, 0o755) })
	if err := dc.PurgeAll(); err != nil {
		t.Errorf("PurgeAll: %v", err)
	}
	if err := dc.Set("new", diskBaseDirEntry()); err != nil {
		t.Fatal(err)
	}
	if _, err := dc.Get("new"); err != nil {
		t.Errorf("nothing is stored after the purge: %v", err)
	}
}
