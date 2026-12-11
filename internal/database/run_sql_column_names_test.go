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
// lost. RunExplorerSQL keeps the header when asked and always passes
// --binary-mode, which stops the client acting on "\! cmd"; RunSQL must not
// change.
func TestRunExplorerSQLArgs(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "mariadb")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldLook, oldCmd := execLookPathFn, execCommandFn
	execLookPathFn = func(string) (string, error) { return bin, nil }
	execCommandFn = exec.Command
	t.Cleanup(func() { execLookPathFn, execCommandFn = oldLook, oldCmd })

	out, err := RunExplorerSQL("SELECT 1", true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "--skip-column-names") || !strings.Contains(out, "--batch") || !strings.Contains(out, "--binary-mode") {
		t.Errorf("RunExplorerSQL(columns) args: %q", out)
	}
	// Write console: bare rows, client commands still off.
	out, err = RunExplorerSQL("SELECT 1", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "--skip-column-names") || !strings.Contains(out, "--binary-mode") {
		t.Errorf("RunExplorerSQL(rows) args: %q", out)
	}
	out, err = runMySQL("SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "--skip-column-names") || strings.Contains(out, "--binary-mode") {
		t.Errorf("RunSQL args changed: %q", out)
	}
}
