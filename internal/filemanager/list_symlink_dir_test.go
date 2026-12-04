//go:build unix

package filemanager

import (
	"os"
	"path/filepath"
	"testing"
)

// F71100: a symlink to a directory inside the web root (a deploy's
// "current -> releases/5") was listed as a file, so the dashboard opened it in
// the editor ("cannot read directory") instead of navigating into it.
func TestListReportsInRootDirSymlinkAsDir(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(base, "releases", "5"), 0o755))
	must(os.WriteFile(filepath.Join(base, "releases", "5", "index.php"), []byte("<?php"), 0o644))
	must(os.Symlink("releases/5", filepath.Join(base, "current")))
	must(os.Symlink(filepath.Join(base, "releases", "5"), filepath.Join(base, "abscur")))
	must(os.Symlink("releases/5/index.php", filepath.Join(base, "filelink")))
	must(os.Symlink(outside, filepath.Join(base, "out")))
	must(os.Symlink("loopb", filepath.Join(base, "loopa")))
	must(os.Symlink("loopa", filepath.Join(base, "loopb")))

	entries, err := List(base, ".")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"current": true, "abscur": true, "releases": true,
		"filelink": false, "out": false, "loopa": false, "loopb": false}
	for _, e := range entries {
		if w, ok := want[e.Name]; ok && e.IsDir != w {
			t.Errorf("%s: is_dir=%v, want %v", e.Name, e.IsDir, w)
		}
		if e.IsDir {
			if _, err := List(base, e.Path); err != nil {
				t.Errorf("%s is reported as a directory but cannot be listed: %v", e.Path, err)
			}
		}
	}
}
