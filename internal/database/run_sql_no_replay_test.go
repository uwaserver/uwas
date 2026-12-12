package database

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F72703: runMySQLClient must not replay a SQL statement across fallback
// connection attempts once the client connected and returned a SQL statement
// error (ERROR NNNN (XXXXX) at line M).
func TestRunMySQLClientStopsOnStatementError(t *testing.T) {
	dir := t.TempDir()
	countFile := filepath.Join(dir, "calls")
	fakeBin := filepath.Join(dir, "mariadb")
	script := fmt.Sprintf(`#!/bin/sh
n=0
if [ -f %q ]; then n=$(cat %q); fi
n=$((n + 1))
echo "$n" > %q
if [ "$n" -eq 1 ]; then
  echo "ERROR 1819 (HY000) at line 3: password policy" >&2
else
  echo "ERROR 1007 (HY000) at line 2: database exists" >&2
fi
exit 1
`, countFile, countFile, countFile)
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origLookPath := execLookPathFn
	origExec := execCommandFn
	execLookPathFn = func(name string) (string, error) {
		if name == "mariadb" {
			return fakeBin, nil
		}
		return "", exec.ErrNotFound
	}
	execCommandFn = exec.Command
	t.Cleanup(func() {
		execLookPathFn = origLookPath
		execCommandFn = origExec
	})

	_, err := RunSQL("CREATE DATABASE x;")
	if err == nil {
		t.Fatal("expected SQL error, got nil")
	}
	raw, _ := os.ReadFile(countFile)
	if got := strings.TrimSpace(string(raw)); got != "1" {
		t.Errorf("mariadb invoked %s times, want 1 (replayed SQL after statement error)", got)
	}
	if !strings.Contains(err.Error(), "ERROR 1819") {
		t.Errorf("original SQL error masked: got %q", err.Error())
	}
}
