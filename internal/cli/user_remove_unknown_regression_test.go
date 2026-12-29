package cli

import (
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/siteuser"
)

// F73726: `uwas user remove` with a misspelt domain said the user was removed.
func TestUserRemoveOfAnUnknownDomainSaysSo(t *testing.T) {
	goos, euid, list, del := userRuntimeGOOS, userOsGeteuid, userListUsersFn, userDeleteUserFn
	defer func() { userRuntimeGOOS, userOsGeteuid, userListUsersFn, userDeleteUserFn = goos, euid, list, del }()
	userRuntimeGOOS = "linux"
	userOsGeteuid = func() int { return 0 }
	userListUsersFn = func() []siteuser.User { return []siteuser.User{{Username: "uwas-shop--test", Domain: "shop.test"}} }
	deleted := ""
	userDeleteUserFn = func(domain string) error { deleted = domain; return nil }
	run := func(domain string) string {
		return captureStdout(t, func() {
			if err := (&UserCommand{}).Run([]string{"remove", domain}); err != nil {
				t.Error(err)
			}
		})
	}
	for _, name := range []string{"shop.test", "Shop.Test"} {
		if out := run(name); deleted != "shop.test" || !strings.Contains(out, "User for shop.test removed") {
			t.Errorf("%s: deleted %q, said %q", name, deleted, out)
		}
	}
	if out := run("shpo.test"); !strings.Contains(out, "nothing was removed") {
		t.Errorf("unknown domain: %q", out)
	}
}
