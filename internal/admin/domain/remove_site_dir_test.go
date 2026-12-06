package domain

import (
	"os"
	"path/filepath"
	"testing"
)

// #143: "Delete files" must remove <webRoot>/<host>, and must leave alone any
// directory that is not this domain's alone.
func TestRemoveSiteDir(t *testing.T) {
	mk := func(t *testing.T) (webRoot, siteDir, root string) {
		t.Helper()
		webRoot = t.TempDir()
		siteDir = filepath.Join(webRoot, "example.local")
		root = filepath.Join(siteDir, "public_html")
		for _, d := range []string{root, filepath.Join(siteDir, "logs")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, "index.php"), []byte("<?php"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	t.Run("removes the site directory", func(t *testing.T) {
		webRoot, siteDir, root := mk(t)
		removed, kept, err := removeSiteDir(webRoot, "example.local", root, nil)
		if err != nil || removed != siteDir || kept != "" {
			t.Fatalf("got removed=%q kept=%q err=%v, want removed=%q", removed, kept, err, siteDir)
		}
		if _, err := os.Stat(siteDir); !os.IsNotExist(err) {
			t.Fatalf("site directory still exists: %v", err)
		}
		if _, err := os.Stat(webRoot); err != nil {
			t.Fatalf("web root removed: %v", err)
		}
	})

	t.Run("keeps a custom root outside the site directory", func(t *testing.T) {
		webRoot, siteDir, _ := mk(t)
		custom := filepath.Join(webRoot, "shared")
		removed, kept, err := removeSiteDir(webRoot, "example.local", custom, nil)
		if err != nil || removed != "" || kept != custom {
			t.Fatalf("got removed=%q kept=%q err=%v", removed, kept, err)
		}
		if _, err := os.Stat(siteDir); err != nil {
			t.Fatalf("site directory removed: %v", err)
		}
	})

	t.Run("keeps a directory another domain still uses", func(t *testing.T) {
		webRoot, siteDir, root := mk(t)
		other := filepath.Join(siteDir, "public_html", "sub")
		removed, kept, err := removeSiteDir(webRoot, "example.local", root, []string{other})
		if err != nil || removed != "" || kept != siteDir {
			t.Fatalf("got removed=%q kept=%q err=%v", removed, kept, err)
		}
		if _, err := os.Stat(root); err != nil {
			t.Fatalf("root removed: %v", err)
		}
	})

	t.Run("keeps a symlinked site directory", func(t *testing.T) {
		webRoot := t.TempDir()
		target := t.TempDir()
		siteDir := filepath.Join(webRoot, "example.local")
		if err := os.Symlink(target, siteDir); err != nil {
			t.Skip("symlinks unsupported:", err)
		}
		removed, kept, err := removeSiteDir(webRoot, "example.local", filepath.Join(siteDir, "public_html"), nil)
		if err != nil || removed != "" || kept != siteDir {
			t.Fatalf("got removed=%q kept=%q err=%v", removed, kept, err)
		}
		if _, err := os.Stat(target); err != nil {
			t.Fatalf("symlink target removed: %v", err)
		}
	})

	t.Run("refuses hostnames that leave the web root", func(t *testing.T) {
		webRoot := t.TempDir()
		for _, h := range []string{"", "..", "../etc", "a/b", `a\b`} {
			removed, kept, err := removeSiteDir(webRoot, h, filepath.Join(webRoot, h, "public_html"), nil)
			if err != nil || removed != "" || kept != "" {
				t.Fatalf("host %q: got removed=%q kept=%q err=%v", h, removed, kept, err)
			}
		}
		if _, err := os.Stat(webRoot); err != nil {
			t.Fatalf("web root removed: %v", err)
		}
	})

	t.Run("missing directory is not an error", func(t *testing.T) {
		webRoot := t.TempDir()
		removed, kept, err := removeSiteDir(webRoot, "gone.local", filepath.Join(webRoot, "gone.local", "public_html"), nil)
		if err != nil || removed != "" || kept != "" {
			t.Fatalf("got removed=%q kept=%q err=%v", removed, kept, err)
		}
	})
}
