package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73481: a copied site was handed to www-data, which RHEL, Rocky and AlmaLinux
// do not have, so it stayed with whoever owned it on the old server.
func TestCopiedSiteGoesToTheHostsWebAccount(t *testing.T) {
	old := userExists
	t.Cleanup(func() { userExists = old })
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$2\" >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(dir, "chown"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	owner := func(accounts ...string) string {
		os.Remove(log)
		userExists = func(n string) bool {
			for _, a := range accounts {
				if a == n {
					return true
				}
			}
			return false
		}
		if err := runChown(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		runCloneChown(t.TempDir())
		b, _ := os.ReadFile(log)
		return strings.TrimSpace(string(b))
	}
	if got := owner("www-data", "nginx"); got != "www-data:www-data\nwww-data:www-data" {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK: Debian")
	if got := owner("apache"); got != "apache:apache\napache:apache" {
		t.Errorf("EXPECTED: apache:apache for migration and clone ACTUAL: %q\nPROBLEM CONFIRMED", got)
	}
}
