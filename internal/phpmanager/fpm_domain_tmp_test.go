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

// A domain kept in the config file is registered at boot, not assigned: on
// the system php-fpm socket it needs its .tmp all the same, or the FastCGI
// handler points its uploads at a directory that cannot exist. A TCP address
// may be another container whose PHP account is unknown, so nothing is made.
func TestRegisterExistingDomainCreatesTmpOnSystemSocket(t *testing.T) {
	m := New(testLogger())
	old := osChownHook
	osChownHook = func(string, int, int) error { return nil }
	t.Cleanup(func() { osChownHook = old })

	sock := t.TempDir()
	m.RegisterExistingDomain("a.test", "8.3", "unix:/run/php/php8.3-fpm.sock", sock, nil)
	if fi, err := os.Lstat(filepath.Join(sock, ".tmp")); err != nil || !fi.IsDir() {
		t.Fatalf(".tmp not created for a system-socket domain: %v", err)
	}

	tcp := t.TempDir()
	m.RegisterExistingDomain("b.test", "8.3", "tcp:php:9000", tcp, nil)
	if _, err := os.Lstat(filepath.Join(tcp, ".tmp")); !os.IsNotExist(err) {
		t.Fatalf(".tmp created for a TCP address: %v", err)
	}
}
