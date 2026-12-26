//go:build unix

package wordpress

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// F72952: FixPermissions set wp-config.php to 644 with the other files and only
// locked it again later, so every local user could read the database password
// meanwhile, and for good when the later chmod failed.
func TestFixPermissionsNeverExposesWPConfig(t *testing.T) {
	snap := saveHooks()
	defer restoreHooks(snap)
	dir := t.TempDir()
	config, index := filepath.Join(dir, "wp-config.php"), filepath.Join(dir, "index.php")
	for _, p := range []string{config, index} {
		if err := os.WriteFile(p, []byte("<?php\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "wp-content"), 0o755); err != nil {
		t.Fatal(err)
	}
	mode := func(p string) os.FileMode {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}
	steps := 0
	execCommandFn = func(string, ...string) *exec.Cmd {
		steps++
		if m := mode(config); m != 0o600 {
			t.Errorf("wp-config.php is %04o at step %d", m, steps)
		}
		return exec.Command("false")
	}
	if _, err := FixPermissions(dir); err != nil {
		t.Fatal(err)
	}
	if steps == 0 || mode(index) != 0o644 {
		t.Fatalf("control: steps=%d index.php=%04o", steps, mode(index))
	}
	if m := mode(config); m != 0o600 {
		t.Fatalf("wp-config.php left at %04o after a failed chmod", m)
	}
}
