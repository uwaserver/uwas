package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRsyncExit puts an rsync first in PATH that copies one file to the target
// and ends with code.
func fakeRsyncExit(t *testing.T, code string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nfor last; do :; done\necho hi > \"$last/index.php\"\necho 'file has vanished: \"/x/sess_1\"'\nexit " + code + "\n"
	if err := os.WriteFile(filepath.Join(dir, "rsync"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// F73480: rsync ends with 24 when files disappeared while it ran, normal for
// sessions and caches of a live site. The copy is complete, but the migration
// or clone was called failed and the copied files were removed again.
func TestFilesVanishedDuringCopyAreNoFailure(t *testing.T) {
	oldChown, oldCloneChown := runChown, runCloneChown
	runChown, runCloneChown = func(string) error { return nil }, func(string) {}
	t.Cleanup(func() { runChown, runCloneChown = oldChown, oldCloneChown })
	run := func(code string) (*MigrateResult, *CloneResult, bool) {
		fakeRsyncExit(t, code)
		m := Migrate(MigrateRequest{SourceHost: "h", SourcePath: "/x", Domain: "a.test", LocalRoot: t.TempDir()})
		root := filepath.Join(t.TempDir(), "clone")
		c := Clone(CloneRequest{SourceDomain: "a.test", TargetDomain: "b.test", SourceRoot: t.TempDir(), TargetRoot: root})
		_, err := os.Stat(filepath.Join(root, "index.php"))
		return m, c, err == nil
	}
	if m, c, kept := run("0"); m.Status != "done" || c.Status != "done" || !kept {
		t.Fatalf("control 0: %+v %+v", m, c)
	}
	if m, c, kept := run("23"); m.Status != "error" || c.Status != "error" || kept {
		t.Fatalf("control 23 (files not transferred): %+v %+v", m, c)
	}
	t.Log("CONTROL OK")
	m, c, kept := run("24")
	if m.Status != "done" || m.Error != "" || !strings.Contains(m.Output, "WARNING") {
		t.Errorf("EXPECTED: migration done, with a warning in its log ACTUAL: %s %q\nPROBLEM CONFIRMED", m.Status, m.Error)
	}
	if c.Status != "done" || c.Error != "" || !kept || !strings.Contains(c.Output, "WARNING") {
		t.Errorf("EXPECTED: clone done, files kept ACTUAL: %s %q kept=%v\nPROBLEM CONFIRMED", c.Status, c.Error, kept)
	}
}
