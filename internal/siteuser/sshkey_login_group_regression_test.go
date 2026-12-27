package siteuser

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F73120: useradd runs with "-g www-data", which creates no group named after
// the account, so "chown <account>:<account>" fails with "invalid group". Every
// key add and removal reported an error and left a root-owned authorized_keys
// that sshd cannot read as the account.
func TestSSHKeyFilesGetAnExistingGroup(t *testing.T) {
	newSharedHomeEnv(t)
	base := execCommandFn
	groups := map[string]bool{"": true, "root": true, "www-data": true} // "" = login group
	owned := map[string]string{}
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		if name == "chown" && args[0] == "-h" {
			owner, group, _ := strings.Cut(args[1], ":")
			if !groups[group] {
				return exec.Command("/bin/sh", "-c", "echo 'chown: invalid group' >&2; exit 1")
			}
			owned[args[2]] = owner
		}
		return base(name, args...)
	}
	root := filepath.Join(t.TempDir(), "a.test", "public_html")
	if _, _, err := CreateUserForWebDir(root, "a.test"); err != nil {
		t.Fatalf("control: create user: %v", err)
	}
	t.Log("CONTROL OK: the account and its directories are set up")
	k1, k2 := sharedHomeTestKey(t), sharedHomeTestKey(t)
	for _, k := range []string{k1, k2} {
		if err := AddSSHKeyForWebDir(root, "a.test", k); err != nil {
			t.Fatalf("EXPECTED: key added\nACTUAL: %v\nPROBLEM CONFIRMED", err)
		}
	}
	keys := filepath.Join(filepath.Dir(root), ".ssh", "authorized_keys")
	delete(owned, keys)
	if err := RemoveSSHKeyForWebDir(root, "a.test", k1); err != nil {
		t.Fatalf("EXPECTED: key removed\nACTUAL: %v\nPROBLEM CONFIRMED", err)
	}
	if got := owned[keys]; got != domainToUsername("a.test") {
		t.Errorf("authorized_keys owner = %q", got)
	}
	if data, _ := os.ReadFile(keys); !strings.Contains(string(data), strings.Fields(k2)[1]) || strings.Contains(string(data), strings.Fields(k1)[1]) {
		t.Errorf("authorized_keys = %q, want only the second key", data)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
