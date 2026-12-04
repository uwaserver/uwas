package siteuser

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestRecreateAfterRootMoveMovesHome: re-creating a site's account after its
// root moved (same host directory, new parent) moved the sshd chroot but left
// the passwd home at the old directory. sshd reads %h/.ssh/authorized_keys,
// while the key API works in the new directory: a key revoked through the API
// kept logging in and newly added keys never did (F71201).
func TestRecreateAfterRootMoveMovesHome(t *testing.T) {
	host, acct := "a.test", domainToUsername("a.test")
	oldHome := filepath.Join(t.TempDir(), host)
	if err := os.MkdirAll(filepath.Join(oldHome, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	keyOld, keyNew := sharedHomeTestKey(t), sharedHomeTestKey(t)
	if err := os.WriteFile(filepath.Join(oldHome, ".ssh", "authorized_keys"), []byte(keyOld+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	newSharedHomeEnv(t, passwdLine(acct, oldHome))
	inner := execCommandFn
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		switch name {
		case "useradd":
			if userHomeDir(args[len(args)-1]) != "" {
				return fakeOutputCmd(9) // account exists
			}
		case "usermod":
			data, _ := os.ReadFile(passwdPath)
			var out []string
			for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
				if f := strings.Split(l, ":"); len(f) >= 6 && f[0] == args[len(args)-1] && args[0] == "-d" {
					f[5] = args[1]
					l = strings.Join(f, ":")
				}
				out = append(out, l)
			}
			if err := os.WriteFile(passwdPath, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
				return fakeOutputCmd(1)
			}
			return fakeOutputCmd(0)
		}
		return inner(name, args...)
	}

	webDir := filepath.Join(t.TempDir(), host, "public_html")
	if _, _, err := CreateUserForWebDir(webDir, host); err != nil {
		t.Fatalf("re-create after move: %v", err)
	}
	if err := RemoveSSHKeyForWebDir(webDir, host, keyOld); err != nil {
		t.Fatal(err)
	}
	if err := AddSSHKeyForWebDir(webDir, host, keyNew); err != nil {
		t.Fatal(err)
	}

	home := userHomeDir(acct)
	if filepath.Clean(home) != filepath.Dir(webDir) {
		t.Errorf("home = %q, want the moved directory %q", home, filepath.Dir(webDir))
	}
	data, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	if strings.Contains(string(data), strings.Fields(keyOld)[1]) {
		t.Error("key revoked through the API is still read by sshd")
	}
	if !strings.Contains(string(data), strings.Fields(keyNew)[1]) {
		t.Error("key added through the API is not read by sshd")
	}
	if got := ListSSHKeysForWebDir(webDir, host); fmt.Sprint(got) != fmt.Sprint([]string{keyNew}) {
		t.Errorf("listed keys %q, want only the new key", got)
	}
}
