package wordpress

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	// Compare the arguments after the wp flags, not the raw log: its --path holds
	// the random temp directory, whose digits could contain "42" or "99" (F72819).
	var deletes []string
	for _, line := range strings.Split(strings.TrimSpace(string(got)), "\n") {
		_, args, _ := strings.Cut(line, " --no-color ")
		deletes = append(deletes, args)
	}
	if want := []string{"post delete 10 --force", "post delete 20 --force"}; !slices.Equal(deletes, want) {
		t.Errorf("delete calls = %q, want only the real IDs %q", deletes, want)
	}
}
