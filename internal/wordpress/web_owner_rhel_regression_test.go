package wordpress

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// F73520: every chown named www-data, which RHEL, Rocky and AlmaLinux do not
// have. The site stayed root's and PHP could not read its 0600 wp-config.php.
func TestSiteFilesGoToTheHostsWebAccount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no chown")
	}
	oldExists, oldExec := webAccountExists, execCommandFn
	t.Cleanup(func() { webAccountExists, execCommandFn = oldExists, oldExec })

	owners := func(account string) []string {
		webAccountExists = func(n string) bool { return n == account }
		var got []string
		execCommandFn = func(name string, args ...string) *exec.Cmd {
			if name == "chown" {
				for _, a := range args {
					if strings.Contains(a, ":") && !slices.Contains(got, a) {
						got = append(got, a)
					}
				}
			}
			return exec.Command("true")
		}
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "wp-content"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "wp-config.php"), []byte("<?php\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := FixPermissions(root)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "Owner set to "+account+":"+account) {
			t.Errorf("%s: output does not name the account: %s", account, out)
		}
		return got
	}

	if got := owners("www-data"); !slices.Equal(got, []string{"www-data:www-data"}) {
		t.Fatalf("control: %v", got)
	}
	if got := owners("apache"); !slices.Equal(got, []string{"apache:apache"}) {
		t.Errorf("EXPECTED: [apache:apache] ACTUAL: %v", got)
	}
}
