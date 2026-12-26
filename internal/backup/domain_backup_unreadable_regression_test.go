//go:build unix

package backup

import (
	"os"
	"path/filepath"
	"testing"
)

// F72926: a web root or domain config that could not be examined was treated
// as absent, and the domain backup was reported as good without it. Symlink
// loops stand in for the failure because permission bits do not stop root.
func TestDomainBackupReportsUnreadableSource(t *testing.T) {
	dir := t.TempDir()
	domains := filepath.Join(dir, "domains.d")
	site := filepath.Join(dir, "site")
	for _, d := range []string{domains, site} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	loop := filepath.Join(dir, "loop")
	if err := os.Symlink("loop", loop); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("bad.example.yaml", filepath.Join(domains, "bad.example.yaml")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, domain, root string
		wantErr            bool
	}{
		{"readable", "ok.example", site, false},
		{"missing root and config", "ok.example", filepath.Join(dir, "gone"), false},
		{"unreadable root", "ok.example", loop, true},
		{"unreadable config", "bad.example", site, true},
	} {
		m, mp := testManager(t)
		m.SetDomainPaths(dir, domains, nil)
		_, err := m.CreateDomainBackup(tc.domain, tc.root, "", "mem")
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, want error %v", tc.name, err, tc.wantErr)
		}
		if tc.wantErr && len(mp.files) != 0 {
			t.Errorf("%s: an incomplete archive was stored", tc.name)
		}
	}
}
