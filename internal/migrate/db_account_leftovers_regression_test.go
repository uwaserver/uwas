package migrate

import (
	"os/exec"
	"strings"
	"testing"
)

// accountServer is a fake local MySQL server with one existing account.
type accountServer struct {
	user, pass  string // existing account
	schema      bool   // the target schema already exists (empty)
	failImport  bool
	writes      []string
	loginChecks int
}

func (s *accountServer) install(t *testing.T) {
	t.Helper()
	origExec, origLook, origTmp := execCommandFn, execLookPathFn, tempDirFn
	t.Cleanup(func() { execCommandFn, execLookPathFn, tempDirFn = origExec, origLook, origTmp })
	dir := t.TempDir()
	tempDirFn = func() string { return dir }
	execLookPathFn = func(n string) (string, error) { return "/fake/" + n, nil }
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "FROM mysql.user"):
			if strings.Contains(joined, "'"+s.user+"'") {
				return exec.Command("echo", "1")
			}
			return exec.Command("echo", "0")
		case strings.Contains(joined, "information_schema.SCHEMATA") && s.schema:
			return exec.Command("echo", "1")
		case strings.Contains(joined, "SELECT COUNT(*)"):
			return exec.Command("echo", "0")
		case len(args) > 1 && args[0] == "-u" && args[1] == s.user:
			s.loginChecks++
			return exec.Command("sh", "-c", `[ "$MYSQL_PWD" = "$1" ]`, "sh", s.pass)
		case strings.HasPrefix(joined, "--binary-mode"):
			if s.failImport {
				return exec.Command("sh", "-c", "echo 'ERROR 1273 (HY000) at line 1: Unknown collation' >&2; exit 1")
			}
		case strings.Contains(joined, "CREATE ") || strings.Contains(joined, "GRANT ") || strings.Contains(joined, "DROP "):
			s.writes = append(s.writes, joined)
		}
		return exec.Command("true")
	}
}

// F73102: CREATE USER IF NOT EXISTS leaves an existing account's password
// alone. The clone was reported as done with a password in its wp-config.php
// that the account does not have.
func TestCloneRefusesAccountWithAnotherPassword(t *testing.T) {
	s := &accountServer{user: "shopuser", pass: "right"}
	s.install(t)
	if err := cloneDBReal("shop", "staging_db", "shopuser", "right", &strings.Builder{}); err != nil {
		t.Fatalf("control: the source's own account and password: %v", err)
	}
	if err := cloneDBReal("shop", "staging_db", "newuser", "any", &strings.Builder{}); err != nil {
		t.Fatalf("control: a new account: %v", err)
	}
	t.Log("CONTROL OK")
	s.writes = nil
	err := cloneDBReal("shop", "staging_db", "shopuser", "generated", &strings.Builder{})
	t.Logf("EXPECTED: an error and nothing changed\nACTUAL: err=%v writes=%q", err, s.writes)
	if err == nil {
		t.Fatal("PROBLEM CONFIRMED: clone succeeded with a password the account does not have")
	}
	if len(s.writes) != 0 {
		t.Fatalf("refused only after changing the server: %q", s.writes)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73103: a failed import left the half-filled schema and the new account
// behind, and every retry was refused because of them.
func TestFailedMigrationImportLeavesNothingBehind(t *testing.T) {
	req := siteMigrateReq(t)
	drops := func(s *accountServer) (db, user bool) {
		for _, w := range s.writes {
			db = db || strings.Contains(w, "DROP DATABASE") && strings.Contains(w, "`shopdb`")
			user = user || strings.Contains(w, "DROP USER") && strings.Contains(w, "'shopuser'@'localhost'")
		}
		return
	}
	ok := &accountServer{}
	ok.install(t)
	if got := migrateDBReal(req, &strings.Builder{}); got != "ok" {
		t.Fatalf("control: %q", got)
	}
	if db, user := drops(ok); db || user {
		t.Fatalf("control: a good import must stay: %q", ok.writes)
	}
	t.Log("CONTROL OK")

	bad := &accountServer{failImport: true}
	bad.install(t)
	if got := migrateDBReal(req, &strings.Builder{}); got != "error: import failed" {
		t.Fatalf("status %q", got)
	}
	db, user := drops(bad)
	t.Logf("EXPECTED: schema and account removed\nACTUAL: %v %v", db, user)
	if !db || !user {
		t.Fatal("PROBLEM CONFIRMED: the failed import blocks every retry")
	}

	// A schema that was there before (empty) is the operator's.
	pre := &accountServer{failImport: true, schema: true}
	pre.install(t)
	migrateDBReal(req, &strings.Builder{})
	if db, user := drops(pre); db || !user {
		t.Fatalf("existing schema dropped=%v, new account dropped=%v", db, user)
	}
	// An account that was there before is refused and never dropped.
	taken := &accountServer{failImport: true, user: "shopuser"}
	taken.install(t)
	migrateDBReal(req, &strings.Builder{})
	if len(taken.writes) != 0 {
		t.Fatalf("existing account touched: %q", taken.writes)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73103 for a clone: only what the failed clone created is removed; the
// source site's own account stays.
func TestFailedCloneImportLeavesNothingBehind(t *testing.T) {
	run := func(s *accountServer, user string) string {
		s.install(t)
		if err := cloneDBReal("shop", "staging_db", user, "right", &strings.Builder{}); (err != nil) != s.failImport {
			t.Fatalf("err = %v, failImport = %v", err, s.failImport)
		}
		return strings.Join(s.writes, "\n")
	}
	if w := run(&accountServer{}, "newuser"); strings.Contains(w, "DROP") {
		t.Fatalf("control: a good clone must stay: %s", w)
	}
	t.Log("CONTROL OK")
	w := run(&accountServer{failImport: true}, "newuser")
	db, user := strings.Contains(w, "DROP DATABASE IF EXISTS `staging_db`"), strings.Contains(w, "DROP USER IF EXISTS 'newuser'@'localhost'")
	t.Logf("EXPECTED: schema and new account removed\nACTUAL: %v %v", db, user)
	if !db || !user {
		t.Fatal("PROBLEM CONFIRMED: the failed clone left its schema or account behind")
	}
	if w := run(&accountServer{failImport: true, user: "shopuser", pass: "right"}, "shopuser"); strings.Contains(w, "DROP USER") {
		t.Fatalf("the source site's account was dropped: %s", w)
	}
	if w := run(&accountServer{failImport: true, schema: true}, "newuser"); strings.Contains(w, "DROP DATABASE") {
		t.Fatalf("a schema that was there before was dropped: %s", w)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
