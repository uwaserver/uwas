package siteuser

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// F73415: SFTP accounts were always created in the group www-data. The RHEL
// family, for which UWAS installs PHP and MariaDB, has no such group, so
// useradd refused every account there.
func TestSFTPAccountUsesTheHostsWebGroup(t *testing.T) {
	for _, tc := range []struct {
		name  string
		web   []string // the host's web accounts in passwd
		group string   // what useradd accepts there
	}{
		{"debian", []string{"www-data:x:33:33::/var/www:/usr/sbin/nologin", "nginx:x:101:102::/:/sbin/nologin"}, "www-data"},
		{"rhel nginx", []string{"apache:x:48:48::/:/sbin/nologin", "nginx:x:986:985::/:/sbin/nologin"}, "985"},
		{"rhel apache", []string{"apache:x:48:48::/:/sbin/nologin"}, "48"},
		{"none", nil, "www-data"},
	} {
		newSharedHomeEnv(t, tc.web...)
		inner := execCommandFn
		var groups []string
		execCommandFn = func(name string, args ...string) *exec.Cmd {
			switch name {
			case "useradd":
				g := args[slices.Index(args, "-g")+1]
				groups = append(groups, g)
				if g != tc.group {
					return fakeOutputCmd(6) // group does not exist
				}
			case "chown":
				if args[0] == "-R" {
					_, g, _ := strings.Cut(args[1], ":")
					groups = append(groups, g)
				}
			}
			return inner(name, args...)
		}
		_, _, err := CreateUserForWebDir(filepath.Join(t.TempDir(), "a.test", "public_html"), "a.test")
		if tc.group == "www-data" {
			if err != nil {
				t.Fatalf("control: %s: %v", tc.name, err)
			}
			t.Log("CONTROL OK")
		}
		if err != nil || !slices.Equal(groups, []string{tc.group, tc.group}) {
			t.Errorf("PROBLEM CONFIRMED: %s: EXPECTED the account in group %s ACTUAL groups %q, error %v", tc.name, tc.group, groups, err)
		}
	}
}
