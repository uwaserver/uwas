package wordpress

// Regression test for #144: Install ran `chown -R www-data:www-data` (step 4)
// before it wrote .htaccess and the mod_rewrite mu-plugin (steps 5 and 6). The
// installer runs as root, so those two files were created root:root while the
// rest of the site belonged to www-data, and WordPress could not update
// .htaccess ("not writable" on the first permalink save).

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallWritesFilesBeforeChown(t *testing.T) {
	snap := saveHooks()
	defer restoreHooks(snap)

	runtimeGOOS = "linux" // the permissions step is skipped on windows
	webRoot := t.TempDir()

	var events []string
	execLookPathFn = fakeLookPathOK
	quiet := fakeCmd("OK\n")
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		if name == "chown" && len(args) > 0 && args[0] == "-R" {
			events = append(events, "chown -R")
		}
		return quiet(name, args...)
	}
	var httpCleanup func()
	httpGetFn, httpCleanup = fakeTarHandlerFunc("fake-tar-content")
	defer httpCleanup()

	osStatFn = os.Stat
	osReadFileFn = os.ReadFile
	osRemoveAllFn = os.RemoveAll
	osRenameFn = os.Rename
	osReadDirFn = os.ReadDir
	osMkdirAllFn = os.MkdirAll
	osWriteFileFn = func(name string, data []byte, perm os.FileMode) error {
		events = append(events, "write "+filepath.Base(name))
		return writeFileNoFollow(name, data, perm)
	}

	Install(InstallRequest{Domain: "test.com", WebRoot: webRoot})

	index := func(event string) int {
		for i, e := range events {
			if e == event {
				return i
			}
		}
		return -1
	}
	t.Logf("EXPECTED: every write before 'chown -R'\nACTUAL: %s", strings.Join(events, ", "))

	chown := index("chown -R")
	if chown < 0 {
		t.Fatalf("the installer never ran chown -R; events: %v", events)
	}
	for _, f := range []string{"write .htaccess", "write uwas-rewrite.php"} {
		i := index(f)
		if i < 0 {
			t.Errorf("%q was never written; events: %v", f, events)
			continue
		}
		if i > chown {
			t.Errorf("%q happens after chown -R, so it stays owned by the installing user", f)
		}
	}
	// Control: wp-config.php was always written before the chown.
	if i := index("write wp-config.php"); i < 0 || i > chown {
		t.Errorf("wp-config.php should be written before chown -R; events: %v", events)
	}
}
