package phpmanager

import (
	"os"
	"path/filepath"
	"testing"
)

// #132: a domain on the system php-fpm gets the .tmp directory the FastCGI
// handler points upload_tmp_dir at; a symlink planted there is left alone.
func TestEnsureFPMDomainTmp(t *testing.T) {
	m := New(testLogger())
	old := osChownHook
	osChownHook = func(string, int, int) error { return nil }
	t.Cleanup(func() { osChownHook = old })

	root := t.TempDir()
	m.ensureFPMDomainTmp("a.test", root)
	if fi, err := os.Lstat(filepath.Join(root, ".tmp")); err != nil || !fi.IsDir() {
		t.Fatalf(".tmp not created: %v", err)
	}

	root2 := t.TempDir()
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root2, ".tmp")); err != nil {
		t.Fatal(err)
	}
	m.ensureFPMDomainTmp("b.test", root2)
	if fi, _ := os.Lstat(filepath.Join(root2, ".tmp")); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("a planted symlink was replaced or followed")
	}
}
