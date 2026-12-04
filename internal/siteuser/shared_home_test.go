package siteuser

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// sharedHomeEnv fakes useradd (it records the account and its -d home in a
// temp passwd), id and chown, and records the owner each chown -h sets.
type sharedHomeEnv struct {
	owners map[string]string // path -> last chown -h owner
}

func newSharedHomeEnv(t *testing.T, passwdLines ...string) *sharedHomeEnv {
	t.Helper()
	snap := saveHooks()
	t.Cleanup(func() { restoreHooks(snap) })
	runtimeGOOS = "linux"
	tmp := t.TempDir()
	passwdPath = filepath.Join(tmp, "passwd")
	if err := os.WriteFile(passwdPath, []byte(strings.Join(append([]string{"root:x:0:0:root:/root:/bin/bash"}, passwdLines...), "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sshdConfigPath = filepath.Join(tmp, "sshd_config")
	if err := os.WriteFile(sshdConfigPath, []byte("Subsystem sftp internal-sftp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &sharedHomeEnv{owners: map[string]string{}}
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		switch name {
		case "useradd":
			home := ""
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-d" {
					home = args[i+1]
				}
			}
			f, err := os.OpenFile(passwdPath, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				return fakeOutputCmd(1)
			}
			fmt.Fprintf(f, "%s:x:1001:33::%s:/usr/sbin/nologin\n", args[len(args)-1], home)
			f.Close()
		case "id":
			if userHomeDir(args[0]) == "" {
				return fakeOutputCmd(1)
			}
		case "chown":
			if args[0] == "-h" {
				e.owners[args[2]] = strings.SplitN(args[1], ":", 2)[0]
			}
		}
		return fakeOutputCmd(0)
	}
	return e
}

func sharedHomeTestKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp)))
}

// keysAcceptedFor returns the keys sshd accepts for host's account: the lines
// of <passwd home>/.ssh/authorized_keys when that file is owned by the account
// (StrictModes ignores it otherwise).
func (e *sharedHomeEnv) keysAcceptedFor(host, domainDir string) []string {
	acct := accountName(host, domainDir)
	home := userHomeDir(acct)
	if home == "" {
		return nil
	}
	path := filepath.Join(home, ".ssh", "authorized_keys")
	data, err := os.ReadFile(path)
	if err != nil || e.owners[path] != acct {
		return nil
	}
	return strings.Fields(strings.ReplaceAll(string(data), "\n", " \n "))
}

func containsKey(keys []string, key string) bool {
	joined := " " + strings.Join(keys, " ") + " "
	return strings.Contains(joined, " "+strings.Fields(key)[1]+" ")
}

// TestSitesSharingAParentDoNotShareHomeOrKeys: the account's home (chroot and
// .ssh directory) is the parent of the web root, so sites whose roots sit
// directly in one directory ("/var/www/a.test", "/var/www/b.test") got the
// same home and authorized_keys. A key a.test's tenant added logged in as
// b.test's account once b.test's own key add re-owned the file (F71200).
func TestSitesSharingAParentDoNotShareHomeOrKeys(t *testing.T) {
	t.Run("shared parent", func(t *testing.T) {
		e := newSharedHomeEnv(t)
		shared := t.TempDir()
		rootA, rootB := filepath.Join(shared, "a.test"), filepath.Join(shared, "b.test")
		keyA, keyB := sharedHomeTestKey(t), sharedHomeTestKey(t)
		if _, _, err := CreateUserForWebDir(rootA, "a.test"); err != nil {
			t.Fatalf("create a.test: %v", err)
		}
		_, _, errB := CreateUserForWebDir(rootB, "b.test")
		_ = AddSSHKeyForWebDir(rootA, "a.test", keyA)
		if errB == nil {
			_ = AddSSHKeyForWebDir(rootB, "b.test", keyB)
		}
		if containsKey(e.keysAcceptedFor("b.test", shared), keyA) {
			t.Fatal("a.test's key is accepted for b.test's account")
		}
		if errB == nil {
			t.Error("b.test's account was given a.test's home")
		}
	})

	t.Run("accounts already sharing a home", func(t *testing.T) {
		shared := t.TempDir()
		newSharedHomeEnv(t, passwdLine(domainToUsername("a.test"), shared), passwdLine(domainToUsername("b.test"), shared))
		if err := AddSSHKeyForWebDir(filepath.Join(shared, "a.test"), "a.test", sharedHomeTestKey(t)); err == nil {
			t.Error("key added into a home another account shares")
		}
		if _, err := os.Stat(filepath.Join(shared, ".ssh", "authorized_keys")); !os.IsNotExist(err) {
			t.Errorf("shared authorized_keys was written: %v", err)
		}
	})

	t.Run("public_html layout", func(t *testing.T) {
		e := newSharedHomeEnv(t)
		base := t.TempDir()
		rootA, rootB := filepath.Join(base, "a.test", "public_html"), filepath.Join(base, "b.test", "public_html")
		keyA, keyB := sharedHomeTestKey(t), sharedHomeTestKey(t)
		for host, root := range map[string]string{"a.test": rootA, "b.test": rootB} {
			if _, _, err := CreateUserForWebDir(root, host); err != nil {
				t.Fatalf("create %s: %v", host, err)
			}
			if _, _, err := CreateUserForWebDir(root, host); err != nil {
				t.Fatalf("re-create %s: %v", host, err)
			}
		}
		if err := AddSSHKeyForWebDir(rootA, "a.test", keyA); err != nil {
			t.Fatal(err)
		}
		if err := AddSSHKeyForWebDir(rootB, "b.test", keyB); err != nil {
			t.Fatal(err)
		}
		got := e.keysAcceptedFor("b.test", filepath.Dir(rootB))
		if !containsKey(got, keyB) || containsKey(got, keyA) {
			t.Errorf("b.test accepts %q; want only its own key", got)
		}
	})
}
