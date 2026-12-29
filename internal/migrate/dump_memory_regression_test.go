package migrate

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// F73552: cloning or migrating a site held its database dump in memory, up to
// three times over.
func TestCloneAndMigrateDumpDoesNotGoThroughMemory(t *testing.T) {
	origExec, origLook := execCommandFn, execLookPathFn
	t.Cleanup(func() { execCommandFn, execLookPathFn = origExec, origLook })
	execLookPathFn = func(n string) (string, error) { return "/fake/" + n, nil }
	const size = 48 << 20
	imported := false
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		line := name + " " + strings.Join(args, " ")
		switch {
		case isMigrateCountProbe(args):
			return exec.Command("echo", "0")
		case strings.Contains(line, "--binary-mode"):
			imported = true
			return exec.Command("sh", "-c", `[ "$(wc -c)" -eq 50331648 ]`)
		case strings.Contains(line, "mysqldump"):
			return exec.Command("head", "-c", "50331648", "/dev/zero")
		}
		return exec.Command("true")
	}
	for name, run := range map[string]func(*strings.Builder) string{
		"clone": func(log *strings.Builder) string {
			if err := cloneDBReal("src", "dst", "u", "p", log); err != nil {
				return err.Error()
			}
			return "ok"
		},
		"migrate": func(log *strings.Builder) string { return migrateDBReal(siteMigrateReq(t), log) },
	} {
		var before, after runtime.MemStats
		var log strings.Builder
		imported = false
		runtime.GC()
		runtime.ReadMemStats(&before)
		got := run(&log)
		runtime.ReadMemStats(&after)
		if got != "ok" || !imported {
			t.Fatalf("control %s: %q\n%s", name, got, log.String())
		}
		if used := after.TotalAlloc - before.TotalAlloc; used > size/3 {
			t.Errorf("%s of a %d MB dump allocated %d MB, want less than a third of the dump", name, size>>20, used>>20)
		}
	}
}
