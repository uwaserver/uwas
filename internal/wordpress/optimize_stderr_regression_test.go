package wordpress

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F72716: OptimizeDatabase must ignore PHP stderr/stdout warning lines and
// never delete live posts/comments whose ID appears in a warning (e.g. "on line 42").
func TestOptimizeDatabaseIgnoresWarningLines(t *testing.T) {
	dir := t.TempDir()
	webRoot := filepath.Join(dir, "www")
	if err := os.MkdirAll(webRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webRoot, "wp-config.php"), []byte("<?php\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	delLog := filepath.Join(dir, "deleted.log")
	fakeWP := filepath.Join(dir, "wp")
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *"post list --post_type=revision --format=ids"*)
    echo "PHP Deprecated: dynamic property in /var/www/plugin.php on line 42" >&2
    exit 0 ;;
  *"post list --post_status=trash --format=ids"*)
    echo "PHP Warning: --flag in plugin.php on line 99"
    echo "10 20"
    exit 0 ;;
  *"list"*"--format=ids"*)
    exit 0 ;;
  *"post delete"*|*"comment delete"*)
    echo "$*" >> %q
    exit 0 ;;
  *) exit 0 ;;
esac
`, delLog)
	if err := os.WriteFile(fakeWP, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	origLookPath := execLookPathFn
	origExec := execCommandFn
	execLookPathFn = func(name string) (string, error) {
		if name == "wp" {
			return fakeWP, nil
		}
		return origLookPath(name)
	}
	execCommandFn = exec.Command
	t.Cleanup(func() {
		execLookPathFn = origLookPath
		execCommandFn = origExec
	})

	res, err := OptimizeDatabase(webRoot)
	if err != nil {
		t.Fatalf("OptimizeDatabase: %v", err)
	}
	if res.RevisionsDeleted != 0 {
		t.Errorf("RevisionsDeleted = %d, want 0", res.RevisionsDeleted)
	}
	if res.TrashDeleted != 2 {
		t.Errorf("TrashDeleted = %d, want 2", res.TrashDeleted)
	}
	got, _ := os.ReadFile(delLog)
	logStr := string(got)
	if strings.Contains(logStr, "42") || strings.Contains(logStr, "99") || strings.Contains(logStr, "--flag") {
		t.Errorf("warning tokens were passed to delete: %q", logStr)
	}
	if !strings.Contains(logStr, "post delete 10 --force") || !strings.Contains(logStr, "post delete 20 --force") {
		t.Errorf("expected IDs 10 and 20 deleted, got: %q", logStr)
	}
}
