package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/siteuser"
)

// The host's own socket units must not decide a test.
func init() { userSSHSocketPorts = func() []int { return nil } }

// F73527: "uwas user add" told port 22 when systemd listens on another one for sshd.
func TestUserAddShowsSSHSocketPort(t *testing.T) {
	euid, create, find, file, goos, socket := userOsGeteuid, userCreateUserFn, findConfigFn, userSSHDConfigFile, userRuntimeGOOS, userSSHSocketPorts
	t.Cleanup(func() {
		userOsGeteuid, userCreateUserFn, findConfigFn, userSSHDConfigFile, userRuntimeGOOS, userSSHSocketPorts = euid, create, find, file, goos, socket
	})
	userRuntimeGOOS = "linux"
	userOsGeteuid = func() int { return 0 }
	findConfigFn = func(string) (string, bool) { return "", false }
	userCreateUserFn = func(root, domain string) (*siteuser.User, string, error) {
		return &siteuser.User{Username: "u", Domain: domain, WebDir: root}, "pw", nil
	}
	userSSHDConfigFile = filepath.Join(t.TempDir(), "missing")
	userSSHSocketPorts = func() []int { return []int{2200} }
	out := captureStdout(t, func() {
		if err := (&UserCommand{}).Run([]string{"add", "a.test"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "Port:      2200\n") {
		t.Errorf("want port 2200:\n%s", out)
	}
}
