//go:build unix

package database

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The DB Explorer shows the first output line as column names, but RunSQL
// passes --skip-column-names, so the first row became the header and was
// lost. RunSQLWithColumnNames must keep the header; RunSQL must not change.
func TestRunSQLWithColumnNamesKeepsHeader(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "mariadb")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldLook, oldCmd := execLookPathFn, execCommandFn
	execLookPathFn = func(string) (string, error) { return bin, nil }
	execCommandFn = exec.Command
	t.Cleanup(func() { execLookPathFn, execCommandFn = oldLook, oldCmd })

	out, err := RunSQLWithColumnNames("SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "--skip-column-names") || !strings.Contains(out, "--batch") {
		t.Errorf("RunSQLWithColumnNames args: %q", out)
	}
	out, err = runMySQL("SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "--skip-column-names") {
		t.Errorf("RunSQL args lost --skip-column-names: %q", out)
	}
}
