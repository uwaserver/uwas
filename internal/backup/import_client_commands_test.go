//go:build unix

package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
)

// Restoring a backup feeds its dump to the client as root. Without
// --binary-mode a dump line "\! cmd" or "system cmd" ran cmd as the UWAS
// process, so a tampered archive in remote storage became a shell.
func TestImportDatabaseDumpDisablesClientCommands(t *testing.T) {
	dir := t.TempDir()
	argv := filepath.Join(dir, "argv")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >" + argv + "\ncat >/dev/null\n"
	if err := os.WriteFile(filepath.Join(dir, "mysql"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := importDatabaseDumpReal([]byte("CREATE TABLE t (i int);\n"), logger.New("error", "text")); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(argv)
	if !strings.Contains(string(got), "--binary-mode\n") {
		t.Errorf("restore client args %q lack --binary-mode", got)
	}
}
