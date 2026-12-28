package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/siteuser"
)

// F73336: "uwas user add" always told port 22, also when sshd listens only on
// another one, as the panel did before F73252.
func TestF73336UserAddShowsSSHPort(t *testing.T) {
	euid, create, find, file, goos := userOsGeteuid, userCreateUserFn, findConfigFn, userSSHDConfigFile, userRuntimeGOOS
	t.Cleanup(func() {
		userOsGeteuid, userCreateUserFn, findConfigFn, userSSHDConfigFile, userRuntimeGOOS = euid, create, find, file, goos
	})
	userRuntimeGOOS = "linux"
	userOsGeteuid = func() int { return 0 }
	findConfigFn = func(string) (string, bool) { return "", false }
	userCreateUserFn = func(root, domain string) (*siteuser.User, string, error) {
		return &siteuser.User{Username: "u", Domain: domain, WebDir: root}, "pw", nil
	}
	for conf, want := range map[string]string{"": "22", "Port 22\nPort 2222\n": "22", "Port 2222\n": "2222"} {
		userSSHDConfigFile = filepath.Join(t.TempDir(), "sshd_config")
		if err := os.WriteFile(userSSHDConfigFile, []byte(conf), 0o600); err != nil {
			t.Fatal(err)
		}
		out := captureStdout(t, func() {
			if err := (&UserCommand{}).Run([]string{"add", "a.test"}); err != nil {
				t.Fatal(err)
			}
		})
		if !strings.Contains(out, "Port:      "+want+"\n") {
			t.Errorf("sshd_config %q: PROBLEM CONFIRMED EXPECTED: port %s ACTUAL:\n%s", conf, want, out)
		} else {
			t.Logf("CONTROL OK %q", conf)
		}
	}
}
