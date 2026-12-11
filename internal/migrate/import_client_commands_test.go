package migrate

import (
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
)

// A dump is fed to the mysql/mariadb client over stdin as root. Without
// --binary-mode the client acts on its own commands in that stream, so a dump
// line "\! cmd" or "system cmd" ran cmd as the UWAS process (root): a migrated
// or uploaded dump is input from another host or another person. Verified
// against MariaDB 11.8 and MySQL 8.4 clients: both run the command by default,
// both refuse it with --binary-mode, and real mariadb-dump/mysqldump output
// (DELIMITER, triggers, routines, blobs, CRLF) imports unchanged.

type importRecorder struct {
	mu    sync.Mutex
	calls [][]string
}

// installImportRecorder answers every client call with success (count probes
// with 0) and records the arguments.
func installImportRecorder(t *testing.T) *importRecorder {
	t.Helper()
	r := &importRecorder{}
	origLook, origExec := execLookPathFn, execCommandFn
	t.Cleanup(func() { execLookPathFn, execCommandFn = origLook, origExec })
	execLookPathFn = func(n string) (string, error) { return "/fake/" + n, nil }
	execCommandFn = func(_ string, args ...string) *exec.Cmd {
		r.mu.Lock()
		r.calls = append(r.calls, slices.Clone(args))
		r.mu.Unlock()
		switch {
		case isMigrateCountProbe(args) || strings.Contains(strings.Join(args, " "), "information_schema"):
			return exec.Command("sh", "-c", "printf 0")
		case slices.Contains(args, "--single-transaction"):
			return exec.Command("sh", "-c", "printf 'CREATE TABLE t (i int);\\n'")
		}
		return exec.Command("sh", "-c", "cat >/dev/null")
	}
	return r
}

// importCall returns the call that loads a dump into db: the database is the
// last argument and no -e statement is given.
func (r *importRecorder) importCall(t *testing.T, db string) []string {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.calls {
		if len(c) > 0 && c[len(c)-1] == db && !slices.Contains(c, "-e") && !slices.Contains(c, "--single-transaction") {
			return c
		}
	}
	t.Fatalf("no import call for %s among %q", db, r.calls)
	return nil
}

func TestDumpImportsDisableClientCommands(t *testing.T) {
	t.Run("cpanel", func(t *testing.T) {
		r := installImportRecorder(t)
		if _, err := ImportCPanelBackup(cpanelDBArchive(t), t.TempDir(), true); err != nil {
			t.Fatal(err)
		}
		if c := r.importCall(t, "alice_wp"); !slices.Contains(c, "--binary-mode") {
			t.Errorf("cPanel dump import args %q lack --binary-mode", c)
		}
	})
	t.Run("site migration", func(t *testing.T) {
		r := installImportRecorder(t)
		if got := migrateDBReal(siteMigrateReq(t), &strings.Builder{}); got != "ok" {
			t.Fatalf("migrateDBReal = %q", got)
		}
		if c := r.importCall(t, "shopdb"); !slices.Contains(c, "--binary-mode") {
			t.Errorf("migration dump import args %q lack --binary-mode", c)
		}
	})
	t.Run("clone", func(t *testing.T) {
		r := installImportRecorder(t)
		if err := cloneDBReal("srcdb", "dstdb", "appuser", "s3cr3t", &strings.Builder{}); err != nil {
			t.Fatal(err)
		}
		if c := r.importCall(t, "dstdb"); !slices.Contains(c, "--binary-mode") {
			t.Errorf("clone import args %q lack --binary-mode", c)
		}
	})
}
