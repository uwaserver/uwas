package migrate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F73164: a cPanel dump that failed half way left the database with the tables
// it had created, and every later import of it was refused with "already has
// tables". The other two imports clean up since F73103.
func TestFailedCPanelDatabaseImportCanBeRetried(t *testing.T) {
	origLook, origExec := execLookPathFn, execCommandFn
	t.Cleanup(func() { execLookPathFn, execCommandFn = origLook, origExec })
	execLookPathFn = func(n string) (string, error) { return "/fake/" + n, nil }
	dump := filepath.Join(t.TempDir(), "shop_wp.sql")
	if err := os.WriteFile(dump, []byte("CREATE TABLE a (x int); BROKEN"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A server with one schema: exists says whether it is there, tables how
	// many tables it has. An import creates a table and then may fail.
	var exists, fail bool
	var tables int
	execCommandFn = func(_ string, args ...string) *exec.Cmd {
		sql := strings.Join(args, " ")
		count := func(yes bool) *exec.Cmd {
			if yes {
				return exec.Command("echo", "1")
			}
			return exec.Command("echo", "0")
		}
		switch {
		case strings.Contains(sql, "information_schema.tables"):
			return count(tables > 0)
		case strings.Contains(sql, "information_schema.SCHEMATA"):
			return count(exists)
		case strings.Contains(sql, "CREATE DATABASE"):
			exists = true
		case strings.Contains(sql, "DROP DATABASE"):
			exists, tables = false, 0
		case strings.HasPrefix(sql, "--binary-mode"):
			tables++
			if fail {
				return exec.Command("sh", "-c", "echo 'ERROR 1064 (42000) at line 1' >&2; exit 1")
			}
		}
		return exec.Command("true")
	}
	run := func() *CPanelResult {
		r := &CPanelResult{Databases: []CPanelDatabase{{Name: "shop_wp", SQLFile: dump}}}
		importCPanelDatabases(r)
		return r
	}
	if r := run(); !r.Databases[0].Imported || len(r.Errors) != 0 || !exists {
		t.Fatalf("control: a good dump: %+v", r)
	}
	t.Log("CONTROL OK")

	exists, tables, fail = false, 0, true
	if r := run(); r.Databases[0].Imported || len(r.Errors) != 1 || !strings.Contains(r.Errors[0], "ERROR 1064") {
		t.Fatalf("control: the failure is reported: %+v", r)
	}
	fail = false
	r := run()
	t.Logf("EXPECTED: the retry with a good dump is imported\nACTUAL: imported=%v errors=%q", r.Databases[0].Imported, r.Errors)
	if !r.Databases[0].Imported {
		t.Fatal("PROBLEM CONFIRMED")
	}

	// An empty schema that was there before is not ours to drop.
	exists, tables, fail = true, 0, true
	run()
	if !exists {
		t.Fatal("a database that existed before the import was dropped")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
