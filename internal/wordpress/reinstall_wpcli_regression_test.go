package wordpress

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F73138 (regression): Reinstall promises to download the core files again to
// repair a damaged install. With WP-CLI present it ran `wp core update`, which
// does nothing on an up-to-date site, and reported "reinstalled".
func TestReinstallDownloadsCoreWithWPCLI(t *testing.T) {
	snap := saveHooks()
	defer restoreHooks(snap)
	execLookPathFn = fakeLookPathOK
	var calls []string
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		calls = append(calls, strings.Join(args, " "))
		return fakeOutputCmd("ok", "", 0)
	}
	root := t.TempDir()
	setVersion := func(php string) {
		if err := os.MkdirAll(filepath.Join(root, "wp-includes"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "wp-includes", "version.php"), []byte(php), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reinstall := func() string {
		calls = nil
		if _, err := ReinstallWordPress(root); err != nil {
			t.Fatal(err)
		}
		return strings.Join(calls, "\n")
	}

	setVersion("<?php\n$wp_version = '6.9.1';\n$wp_local_package = 'tr_TR';\n")
	if _, err := UpdateCore(root); err != nil || !strings.Contains(strings.Join(calls, "\n"), "core update") {
		t.Fatalf("control: update must run wp core update: %v %q", err, calls)
	}
	t.Log("CONTROL OK")
	got := reinstall()
	t.Logf("EXPECTED: core download --skip-content --force ACTUAL: %s", got)
	for _, want := range []string{"core download", "--skip-content", "--force", "--version=6.9.1", "--locale=tr_TR"} {
		if !strings.Contains(got, want) {
			t.Fatalf("PROBLEM CONFIRMED: reinstall does not download the core files (no %q): %s", want, got)
		}
	}
	// version.php is the site's own file: anything unexpected stays off argv.
	setVersion("<?php\n$wp_version = '6.9 --exec=x';\n$wp_local_package = 'tr --exec=x';\n")
	if got := reinstall(); !strings.Contains(got, "core download") || strings.Contains(got, "exec=x") {
		t.Fatalf("unexpected version passed on: %s", got)
	}
}
