package migrate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F72720: cloneDBReal must refuse to overwrite an existing non-empty target
// database and must report CREATE DATABASE errors.
func TestCloneDBRefusesExistingNonEmptyTargetAndSurfacesCreateError(t *testing.T) {
	dir := t.TempDir()
	importLog := filepath.Join(dir, "imports.log")
	fakeMaria := filepath.Join(dir, "mariadb")
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *"information_schema.tables"*"existing_live_db"*) echo "5"; exit 0 ;;
  *"information_schema.tables"*"fail_create_db"*) echo "0"; exit 0 ;;
  *"CREATE DATABASE"*"fail_create_db"*) echo "denied" >&2; exit 1 ;;
  *"--binary-mode"*) echo "$*" >> %q; cat >/dev/null; exit 0 ;;
  *) cat >/dev/null 2>&1; exit 0 ;;
esac
`, importLog)
	if err := os.WriteFile(fakeMaria, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origLookPath := execLookPathFn
	origExec := execCommandFn
	execLookPathFn = func(name string) (string, error) {
		if name == "mariadb" {
			return fakeMaria, nil
		}
		return "", exec.ErrNotFound
	}
	execCommandFn = exec.Command
	t.Cleanup(func() {
		execLookPathFn = origLookPath
		execCommandFn = origExec
	})

	var log strings.Builder
	if err := cloneDBReal("prod_db", "existing_live_db", "u", "p", &log); err == nil {
		t.Fatal("cloneDBReal succeeded against existing non-empty target DB")
	}
	if err := cloneDBReal("prod_db", "fail_create_db", "u", "p", &log); err == nil {
		t.Fatal("cloneDBReal ignored CREATE DATABASE error")
	}
	if b, _ := os.ReadFile(importLog); len(b) > 0 {
		t.Fatalf("import ran despite refusal/create error: %q", string(b))
	}
}

// F72721: ParseNginx must not treat regex quantifier braces ({4}, {1,2}) in a
// location header as closing a one-line location block.
func TestParseNginxRegexQuantifierBracesKeepLocationScope(t *testing.T) {
	conf := `
server {
    server_name example.com;
    root /var/www/html;
    location ~ ^/secret/[0-9]{4}$ {
        deny all;
    }
    location ~ ^/api/v[0-9]{1,2}/ {
        proxy_pass http://127.0.0.1:9000;
    }
}
`
	blocks, err := ParseNginx(strings.NewReader(conf))
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 {
		t.Fatalf("got %d server blocks, want 1", len(blocks))
	}
	b := blocks[0]
	if b.ProxyPass != "" {
		t.Errorf("location proxy_pass leaked to server level: %q", b.ProxyPass)
	}
	if len(b.Locations) != 2 || !b.Locations[0].DenyAll || b.Locations[1].ProxyPass != "http://127.0.0.1:9000" {
		t.Errorf("unexpected locations: %+v", b.Locations)
	}
}

// F72722: updateWPConfigDB must skip commented-out define() statements and
// update the active DB_* defines.
func TestUpdateWPConfigDBSkipsCommentedDefines(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "wp-config.php")
	src := `<?php
// define('DB_NAME', 'old_dev_db');
# define('DB_USER', 'old_user');
/* define('DB_PASSWORD', 'old_pass'); */
$u = 'https://example.com'; define('DB_NAME', 'prod_db');
define('DB_USER', 'prod_user');
define('DB_PASSWORD', 'prod_pass');
define('DB_HOST', 'localhost');
`
	if err := os.WriteFile(cfgPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	if err := updateWPConfigDB(cfgPath, "staging_db", "stg_user", "stg_pass", &log); err != nil {
		t.Fatal(err)
	}
	gotBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	for _, old := range []string{"'prod_db'", "'prod_user'", "'prod_pass'"} {
		if strings.Contains(got, old) {
			t.Errorf("active %s was not replaced:\n%s", old, got)
		}
	}
	for _, want := range []string{"// define('DB_NAME', 'old_dev_db');", "'staging_db'", "'stg_user'", "'stg_pass'"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s:\n%s", want, got)
		}
	}
}
