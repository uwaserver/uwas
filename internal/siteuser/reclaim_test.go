//go:build unix

package siteuser

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Fix Permissions gave every file to the web account, and the site's SFTP user
// could no longer change them.
func TestReclaimWebDirGivesTheSiteBackToItsSFTPUser(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("needs a uid other than root for the web account")
	}
	snap := saveHooks()
	t.Cleanup(func() { restoreHooks(snap) })
	runtimeGOOS = "linux"
	osReadFileFn, osStatFn = os.ReadFile, os.Stat
	base := t.TempDir()
	dir := func(host string) string { return filepath.Join(base, host, "public_html") }
	for _, host := range []string{"wp.example.com", "none.example.com"} {
		if err := os.MkdirAll(filepath.Join(dir(host), "uploads"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldPasswd, oldSSHD := passwdPath, sshdConfigPath
	t.Cleanup(func() { passwdPath, sshdConfigPath = oldPasswd, oldSSHD })
	passwdPath, sshdConfigPath = filepath.Join(base, "passwd"), filepath.Join(base, "sshd_config")
	user := domainToUsername("wp.example.com")
	passwd := fmt.Sprintf("www-data:x:%d:33::/var/www:/usr/sbin/nologin\n%s:x:1999:33::%s:/usr/sbin/nologin\n",
		os.Getuid(), user, filepath.Join(base, "wp.example.com"))
	if err := os.WriteFile(passwdPath, []byte(passwd), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls []string
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return exec.Command("true")
	}

	if got, err := ReclaimWebDir(dir("none.example.com")); err != nil || got != "" || len(calls) != 0 {
		t.Fatalf("a site without an account was touched: %q %v %v", got, err, calls)
	}
	got, err := ReclaimWebDir(dir("wp.example.com") + "/")
	if err != nil || got != user {
		t.Fatalf("ReclaimWebDir = %q, %v; want %q", got, err, user)
	}
	if want := "chown -R " + user + ":www-data " + dir("wp.example.com"); len(calls) == 0 || calls[0] != want {
		t.Errorf("ran %v, want first %q", calls, want)
	}
	for host, want := range map[string]os.FileMode{"wp.example.com": 0o775, "none.example.com": 0o755} {
		fi, err := os.Stat(filepath.Join(dir(host), "uploads"))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s uploads is %04o, want %04o", host, fi.Mode().Perm(), want)
		}
	}
}
