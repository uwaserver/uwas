//go:build unix

package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// F72921: mysqldump leaves stored routines and events out unless asked, so a
// backup reported as complete had lost them.
// F72922: a dump holding the mysql schema only recreates the grant tables; the
// server keeps using the old ones, and the sites' accounts do not work, until
// FLUSH PRIVILEGES, which --flush-privileges adds to the dump.
func TestDumpsAreComplete(t *testing.T) {
	for _, bin := range []string{"mysqldump", "mariadb-dump"} {
		t.Setenv("PATH", "/usr/bin:/bin")
		if p, err := lookClient("mysqldump", "mariadb-dump"); err == nil && bin == "mariadb-dump" {
			t.Skipf("host has its own %s", p)
		}
		rec := fakeMySQLClient(t, bin)
		if _, err := dumpDatabaseReal("wp_site"); err != nil {
			t.Fatal(err)
		}
		one := strings.Split(readRecord(t, rec), "\n")
		if _, err := dumpAllDatabasesReal(); err != nil {
			t.Fatal(err)
		}
		all := strings.Split(readRecord(t, rec), "\n")
		for _, opt := range []string{"--routines", "--events"} {
			if !slices.Contains(one, opt) || !slices.Contains(all, opt) {
				t.Errorf("%s: %s missing (F72921): single %q, all %q", bin, opt, one, all)
			}
		}
		if !slices.Contains(all, "--flush-privileges") {
			t.Errorf("%s: --flush-privileges missing from the full dump (F72922): %q", bin, all)
		}
		if slices.Contains(one, "--flush-privileges") {
			t.Errorf("%s: a single database holds no grants, got %q", bin, one)
		}
	}
}

// limitedDumpClient installs a mysqldump that writes part of a dump and fails
// when asked for routines, events or a privilege flush, as for an account
// without those rights. With broken set it fails in every case.
func limitedDumpClient(t *testing.T, broken bool) (rec string) {
	t.Helper()
	dir := t.TempDir()
	rec = filepath.Join(dir, "calls")
	fail := ""
	if broken {
		fail = "echo 'mysqldump: plain attempt failed' >&2; exit 3"
	}
	script := `#!/bin/sh
echo "$*" >> '` + rec + `'
for a in "$@"; do case "$a" in
--routines|--events|--flush-privileges) echo 'PARTIAL FIRST ATTEMPT'; echo 'mysqldump: Access denied for routines' >&2; exit 2;;
esac; done
` + fail + `
echo 'CREATE TABLE t (i int);'
`
	if err := os.WriteFile(filepath.Join(dir, "mysqldump"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return rec
}

// captureWarnings points m at a logger whose output is returned by the func.
func captureWarnings(t *testing.T, m *BackupManager) func() string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	out, errOut := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = f, f
	m.logger = logger.New("warn", "text")
	os.Stdout, os.Stderr = out, errOut
	return func() string {
		m.logger.Flush(5 * time.Second)
		b, _ := os.ReadFile(f.Name())
		return string(b)
	}
}

func archiveEntry(t *testing.T, archive []byte, name string) (string, bool) {
	t.Helper()
	gr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return "", false
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Name == name {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			return string(b), true
		}
	}
}

// F72921: a dump account without the rights to read routines or events made
// the whole dump fail, so a backup that used to hold the database lost it.
func TestDumpFallsBackForLimitedAccount(t *testing.T) {
	origDocker := dockerDumpFn
	dockerDumpFn = nil
	t.Cleanup(func() { dockerDumpFn = origDocker })
	const table = "CREATE TABLE t (i int);\n"

	for _, tc := range []struct {
		name, entry string
		missing     []string
		create      func(m *BackupManager) (*BackupInfo, error)
	}{
		{"full", "databases/native-all-databases.sql", []string{"routines", "events", "FLUSH PRIVILEGES"},
			func(m *BackupManager) (*BackupInfo, error) { return m.CreateBackup("mem") }},
		{"domain", "database/shop.sql", []string{"routines", "events"},
			func(m *BackupManager) (*BackupInfo, error) {
				return m.CreateDomainBackup("example.com", "", "shop", "mem")
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := limitedDumpClient(t, false)
			m, mp := testManager(t)
			cfg := filepath.Join(t.TempDir(), "uwas.yaml")
			if err := os.WriteFile(cfg, []byte("global: {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			m.SetPaths(cfg, "")
			logs := captureWarnings(t, m)
			info, err := tc.create(m)
			if err != nil {
				t.Fatalf("backup failed for a limited account: %v", err)
			}
			if got, _ := archiveEntry(t, mp.files[info.Name], tc.entry); got != table {
				t.Errorf("%s = %q, want only the second attempt's dump %q", tc.entry, got, table)
			}
			out := logs()
			for _, want := range append(tc.missing, "Access denied for routines") {
				if !strings.Contains(out, want) {
					t.Errorf("warning does not mention %q:\n%s", want, out)
				}
			}
			if calls := strings.Count(readRecord(t, rec), "\n"); calls != 2 {
				t.Errorf("client ran %d times, want 2", calls)
			}
		})
	}

	// Both attempts fail: the first error is reported, no dump is returned.
	for name, run := range map[string]func() ([]byte, error){
		"full":   dumpAllDatabasesReal,
		"single": func() ([]byte, error) { return dumpDatabaseReal("shop") },
	} {
		rec := limitedDumpClient(t, true)
		out, err := run()
		var ee *exec.ExitError
		if len(out) != 0 || !errors.As(err, &ee) || ee.ExitCode() != 2 || !strings.Contains(string(ee.Stderr), "routines") {
			t.Errorf("%s: out=%q err=%v, want no dump and the first attempt's error", name, out, err)
		}
		if calls := strings.Count(readRecord(t, rec), "\n"); calls != 2 {
			t.Errorf("%s: client ran %d times, want 2", name, calls)
		}
	}
}
