package wordpress

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// The site's SFTP user gets the files back after they were handed to the web
// account, as the last ownership change; a failure is reported.
func TestPermissionStepsReturnTheSiteToItsSFTPUser(t *testing.T) {
	for name, run := range map[string]func(root string) string{
		"fix permissions": func(root string) string { out, _ := FixPermissions(root); return out },
		"install": func(root string) string {
			var log strings.Builder
			setWordPressPermissions(root, &log)
			return log.String()
		},
	} {
		for _, fail := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				snap := saveHooks()
				old := reclaimWebDirFn
				t.Cleanup(func() { restoreHooks(snap); reclaimWebDirFn = old })
				runtimeGOOS = "linux"
				root := seedWPConfig(t, wpConfigComplete)
				var steps []string
				execCommandFn = func(name string, _ ...string) *exec.Cmd {
					steps = append(steps, name)
					return exec.Command("true")
				}
				reclaimWebDirFn = func(dir string) (string, error) {
					if dir != root {
						t.Errorf("reclaimed %q, want %q", dir, root)
					}
					steps = append(steps, "reclaim")
					if fail {
						return "", errors.New("refused")
					}
					return "uwas-site", nil
				}
				out := run(root)
				if len(steps) < 2 || steps[len(steps)-1] != "reclaim" {
					t.Errorf("the site user did not get the files last: %v", steps)
				}
				if got := strings.Contains(out, "WARNING: 1 permission step(s) failed"); got != fail {
					t.Errorf("failure reported = %v, want %v:\n%s", got, fail, out)
				}
				if got := strings.Contains(out, "SFTP user uwas-site"); got == fail {
					t.Errorf("new owner named = %v:\n%s", got, out)
				}
			})
		}
	}
}
