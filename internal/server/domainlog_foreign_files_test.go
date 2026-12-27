package server

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// F73170: only the archives rotation writes (base.<timestamp>[.gz], base.N) are
// backups of a log. Every file whose name starts with "base." was taken for one,
// so the live log of a neighbouring site ("example.com.tr" next to
// "example.com") used up a retention slot and was deleted after max_age.
func TestRotatedFilesLeaveNeighbourLogsAlone(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "example.com")
	write := func(name string, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x\n"), 0o640); err != nil {
			t.Fatal(err)
		}
		when := time.Now().Add(-age)
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	old := 40 * 24 * time.Hour
	write("example.com", 0)
	write("example.com.tr", old)
	write("example.com.tr.20260101-010101.000000001.gz", time.Hour)
	write("example.com.notes", old)
	write("example.com.20260101-010101.000000001.gz", old)
	write("example.com.20260201-010101", old)
	write("example.com.3", old)
	write("example.com.20260301-010101.000000001", time.Hour)
	write("example.com.20260302-010101.000000001.gz", time.Hour)

	names := func() []string {
		es, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range es {
			out = append(out, e.Name())
		}
		sort.Strings(out)
		return out
	}
	has := func(name string) bool {
		for _, n := range names() {
			if n == name {
				return true
			}
		}
		return false
	}

	m := newDomainLogManager()
	f, err := os.OpenFile(base, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	m.files[base] = &domainLogFile{f: f, path: base, rotate: config.RotateConfig{}}
	defer m.Close()
	m.cleanupOld()

	// Control: expired archives of this log go.
	for _, n := range []string{"example.com.20260101-010101.000000001.gz", "example.com.20260201-010101", "example.com.3"} {
		if has(n) {
			t.Fatalf("control: expired archive %s was kept: %v", n, names())
		}
	}
	t.Log("CONTROL OK")
	for _, n := range []string{"example.com.tr", "example.com.notes"} {
		if !has(n) {
			t.Errorf("PROBLEM CONFIRMED: %s is not an archive of example.com but was deleted", n)
		}
	}

	write("example.com.tr", 0)
	pruneBackups(base, 2)
	for _, n := range []string{"example.com.20260301-010101.000000001", "example.com.20260302-010101.000000001.gz"} {
		if !has(n) {
			t.Errorf("PROBLEM CONFIRMED: archive %s was pruned within max_backups=2: %v", n, names())
		}
	}
}
