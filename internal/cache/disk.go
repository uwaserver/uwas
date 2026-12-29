package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DiskCache is a file-based L2 cache with hash-based directory sharding.
type DiskCache struct {
	baseDir   string
	maxBytes  int64
	mu        sync.RWMutex
	usedBytes atomic.Int64
}

// NewDiskCache creates a disk cache at the given directory.
// It scans existing cache files to initialise usedBytes so the accounting
// stays correct across restarts.
func NewDiskCache(baseDir string, maxBytes int64) *DiskCache {
	if err := os.MkdirAll(baseDir, 0750); err != nil {
		log.Printf("cache: cannot create base dir %q: %v", baseDir, err)
	}
	// filepath.WalkDir does not descend into a root that is a symlink, so with a
	// linked disk_path purges by tag and the cleanup sweep found nothing (F72869).
	if resolved, err := filepath.EvalSymlinks(baseDir); err == nil {
		baseDir = resolved
	}
	if err := os.Chmod(baseDir, 0750); err != nil {
		log.Printf("cache: failed to harden base dir permissions: %v", err)
	}
	dc := &DiskCache{
		baseDir:  baseDir,
		maxBytes: maxBytes,
	}

	// Walk existing files to seed usedBytes.
	var total int64
	filepath.WalkDir(baseDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if err := os.Chmod(path, 0750); err != nil {
				log.Printf("cache: failed to harden dir permissions: %v", err)
			}
			return nil
		}
		if removeOrphanTemp(path, d) {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || filepath.Ext(path) != ".cache" {
			return nil
		}
		if err := os.Chmod(path, 0600); err != nil {
			log.Printf("cache: failed to harden file permissions: %v", err)
		}
		if info, err := d.Info(); err == nil {
			total += diskCost(info.Size())
		}
		return nil
	})
	dc.usedBytes.Store(total)

	return dc
}

// diskBlockSize is the unit a filesystem allocates in. A file is charged to
// DiskLimit at whole blocks: counted at its length, an entry of a few hundred
// bytes (a cached 404 or redirect) took a tenth or less of the 4 KiB it holds,
// so many small entries filled the disk to many times the limit (F14704).
const diskBlockSize = 4096

// diskCost is the space a file of size bytes takes on disk.
func diskCost(size int64) int64 {
	if size <= 0 {
		return 0
	}
	return (size + diskBlockSize - 1) / diskBlockSize * diskBlockSize
}

// Get reads a cached response from disk.
func (dc *DiskCache) Get(key string) (*CachedResponse, error) {
	dc.mu.RLock()
	defer dc.mu.RUnlock()

	path := dc.path(key)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Deserialize(data)
}

// Set writes a cached response to disk.
func (dc *DiskCache) Set(key string, resp *CachedResponse) error {
	dc.mu.Lock()
	defer dc.mu.Unlock()

	data := resp.Serialize()

	path := dc.path(key)

	// Account for an existing file at this key (TTL refresh re-caches the same
	// key constantly). Without subtracting the old size, usedBytes inflates on
	// every overwrite until it crosses maxBytes and silently disables the cache.
	var oldSize int64
	if info, err := os.Stat(path); err == nil {
		oldSize = diskCost(info.Size())
	} else if !os.IsNotExist(err) {
		// An unreadable path may still contain the previous response.
		return err
	}

	currentBytes := dc.usedBytes.Load()
	accountedOldSize := min(oldSize, currentBytes)
	projectedBytes := currentBytes - accountedOldSize + diskCost(int64(len(data)))
	// Check disk limit against the projected total after this write.
	if dc.maxBytes > 0 && projectedBytes > dc.maxBytes {
		// Silently skip if over limit, but not leave the older response this one
		// replaces: it was served again once memory dropped the newer (F72911).
		if oldSize > 0 {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
			dc.subtractUsedBytes(oldSize)
		}
		return nil
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".uwas-cache-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		if rmErr := os.Remove(tmpPath); rmErr != nil && !os.IsNotExist(rmErr) {
			log.Printf("cache: temp file removal failed: %v", rmErr)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replaceCacheFile(tmpPath, path); err != nil {
		return err
	}

	dc.usedBytes.Store(projectedBytes)
	return nil
}

func replaceCacheFile(tmpPath, path string) error {
	if err := os.Rename(tmpPath, path); err != nil {
		// Windows does not replace an existing destination with os.Rename.
		// Operations remain serialized by DiskCache.mu during this fallback.
		if runtime.GOOS != "windows" {
			return err
		}
		if removeErr := os.Remove(path); removeErr != nil && !os.IsNotExist(removeErr) {
			return removeErr
		}
		return os.Rename(tmpPath, path)
	}
	return nil
}

// Delete removes a cached file from disk.
func (dc *DiskCache) Delete(key string) {
	dc.mu.Lock()
	defer dc.mu.Unlock()

	path := dc.path(key)
	info, statErr := os.Stat(path)
	if err := os.Remove(path); err == nil && statErr == nil {
		dc.subtractUsedBytes(diskCost(info.Size()))
	}
}

// PurgeAll removes all cache files.
func (dc *DiskCache) PurgeAll() error {
	dc.mu.Lock()
	defer dc.mu.Unlock()

	// Empty the directory but keep it: removing it fails when it is a mount
	// point or its parent is not writable, and the freed bytes then stayed
	// charged against the limit (F72871).
	entries, err := os.ReadDir(dc.baseDir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var firstErr error
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dc.baseDir, e.Name())); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		// RemoveAll can delete some files even when it returns an error.
		// Keep the previous charge if we cannot count all survivors.
		var remaining int64
		err := filepath.WalkDir(dc.baseDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || d.Type()&os.ModeSymlink != 0 || filepath.Ext(path) != ".cache" {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			remaining += diskCost(info.Size())
			return nil
		})
		if err == nil {
			dc.usedBytes.Store(remaining)
		}
		return firstErr
	}
	dc.usedBytes.Store(0)
	return nil
}

// PurgeByTag removes all cache entries matching any of the given tags.
func (dc *DiskCache) PurgeByTag(tags ...string) int {
	dc.mu.Lock()
	defer dc.mu.Unlock()

	var count int
	tagSet := make(map[string]bool, len(tags))
	for _, t := range tags {
		tagSet[t] = true
	}

	filepath.WalkDir(dc.baseDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if filepath.Ext(path) != ".cache" {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}

		resp, err := Deserialize(data)
		if err != nil {
			// Remove corrupt entries.
			if info, infoErr := d.Info(); infoErr == nil {
				if removeErr := os.Remove(path); removeErr == nil {
					dc.subtractUsedBytes(diskCost(info.Size()))
				}
			}
			return nil
		}

		// Check if any tag matches.
		for _, t := range resp.Tags {
			if tagSet[t] {
				if info, infoErr := d.Info(); infoErr == nil {
					if removeErr := os.Remove(path); removeErr == nil {
						dc.subtractUsedBytes(diskCost(info.Size()))
						count++
					}
				}
				break
			}
		}
		return nil
	})

	return count
}

// StartCleanup starts a background sweep that removes expired entries so
// dead files don't pin usedBytes at maxBytes and silently disable Set.
func (dc *DiskCache) StartCleanup(ctx context.Context, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				dc.cleanExpired()
			}
		}
	}()
}

// cleanExpired removes every entry past TTL+grace, plus corrupt files.
//
// The files are read without the lock: holding it for the whole sweep left every
// lookup waiting while gigabytes were read (F72987). Only what looks dead is
// checked again under it, since a Set may have replaced the file meanwhile.
func (dc *DiskCache) cleanExpired() {
	filepath.WalkDir(dc.baseDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".uwas-cache-") {
			dc.mu.Lock()
			defer dc.mu.Unlock()
			if _, err := os.Lstat(path); err == nil { // a Set's, finished since
				removeOrphanTemp(path, d)
			}
			return nil
		}
		if filepath.Ext(path) != ".cache" || !deadCacheFile(path) {
			return nil
		}
		dc.removeIfDead(path)
		return nil
	})
}

// A lookup or sweep can observe an expired entry just before Set replaces
// it. Check the current file under the write lock before removing it.
func (dc *DiskCache) removeIfDead(path string) {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if info, err := os.Lstat(path); err == nil && deadCacheFile(path) && os.Remove(path) == nil {
		dc.subtractUsedBytes(diskCost(info.Size()))
	}
}

// deadCacheFile reports whether the entry stored at path is expired or corrupt.
func deadCacheFile(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	resp, err := Deserialize(data)
	return err != nil || resp.IsExpired()
}

// removeOrphanTemp deletes a ".uwas-cache-*" temp file left by a Set that was
// killed between CreateTemp and Rename. Callers run before any Set exists or
// under dc.mu, and Set holds dc.mu for the whole temp-file lifetime, so any such
// file seen here is dead. It reports whether path was one.
func removeOrphanTemp(path string, d fs.DirEntry) bool {
	if d.IsDir() || d.Type()&os.ModeSymlink != 0 || !strings.HasPrefix(d.Name(), ".uwas-cache-") {
		return false
	}
	if err := os.Remove(path); err != nil {
		log.Printf("cache: orphan temp file removal failed: %v", err)
	}
	return true
}

func (dc *DiskCache) subtractUsedBytes(size int64) {
	current := dc.usedBytes.Load()
	if size >= current {
		dc.usedBytes.Store(0)
		return
	}
	dc.usedBytes.Store(current - size)
}

// path places an entry by key. The two directory levels only shard (FNV-1a is
// fine for that), but the file name must identify the key: Get never compares
// the stored key, so a 64-bit non-cryptographic hash let two attacker-chosen
// URLs with equal hashes share one file and one be served the other's response
// (F3403). SHA-256 makes such a pair infeasible to construct.
func (dc *DiskCache) path(key string) string {
	d1, d2 := KeyPrefix(key)
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dc.baseDir, d1, d2, hex.EncodeToString(sum[:])+".cache")
}
