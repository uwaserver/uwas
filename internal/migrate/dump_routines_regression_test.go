package migrate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F73041: mysqldump leaves stored procedures, functions and events out unless
// asked for them, so a cloned or migrated site lost them while the copy
// reported success.
func TestCloneAndMigrateCopyStoredRoutines(t *testing.T) {
	origExec, origLook := execCommandFn, execLookPathFn
	t.Cleanup(func() { execCommandFn, execLookPathFn = origExec, origLook })
	execLookPathFn = func(n string) (string, error) { return "/fake/" + n, nil }

	// The fake mysqldump behaves as documented; refuse makes it fail for an
	// account that may not read routines.
	for _, tc := range []struct {
		name            string
		refuse, wantAll bool
	}{{"full rights", false, true}, {"account without the rights", true, false}} {
		for kind, copyDB := range map[string]func(*strings.Builder) string{
			"clone": func(log *strings.Builder) string {
				if err := cloneDBReal("src", "dst", "u", "p", log); err != nil {
					return err.Error()
				}
				return "ok"
			},
			"migrate": func(log *strings.Builder) string { return migrateDBReal(siteMigrateReq(t), log) },
		} {
			t.Run(kind+" "+tc.name, func(t *testing.T) {
				imported := filepath.Join(t.TempDir(), "imported.sql")
				execCommandFn = func(name string, args ...string) *exec.Cmd {
					line := name + " " + strings.Join(args, " ")
					switch {
					case isMigrateCountProbe(args):
						return exec.Command("echo", "0")
					case strings.Contains(line, "--binary-mode"):
						return exec.Command("sh", "-c", `cat > "$1"`, "sh", imported)
					case strings.Contains(line, "mysqldump"):
						sql := "CREATE TABLE t;\n"
						all := strings.Contains(line, "--routines") && strings.Contains(line, "--events")
						if all && tc.refuse {
							return exec.Command("sh", "-c", "echo partial; echo 'insufficient privileges' >&2; exit 2")
						}
						if strings.Contains(line, "--routines") {
							sql += "CREATE PROCEDURE p;\n"
						}
						if strings.Contains(line, "--events") {
							sql += "CREATE EVENT e;\n"
						}
						return exec.Command("printf", "%s", sql)
					}
					return exec.Command("true")
				}
				var log strings.Builder
				if got := copyDB(&log); got != "ok" {
					t.Fatalf("result %q\n%s", got, log.String())
				}
				b, _ := os.ReadFile(imported)
				got := string(b)
				if !strings.HasPrefix(got, "CREATE TABLE t") {
					t.Fatalf("control: tables not copied: %q", got)
				}
				t.Log("CONTROL OK")
				if all := strings.Contains(got, "PROCEDURE") && strings.Contains(got, "EVENT"); all != tc.wantAll {
					t.Errorf("EXPECTED: routines and events copied = %v\nACTUAL: %q\nPROBLEM CONFIRMED", tc.wantAll, got)
				}
				if warned := strings.Contains(log.String(), "WARNING"); warned == tc.wantAll {
					t.Errorf("warning about missing routines = %v, log %q", warned, log.String())
				}
			})
		}
	}
}
