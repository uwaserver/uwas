//go:build unix

package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
)

// F73243: a failed dump or import reached the panel as "exit status 2"; what
// the client said (access denied, unknown database, no socket) was dropped or
// only logged.
func TestDumpAndImportErrorsCarryTheClientsReason(t *testing.T) {
	bin := t.TempDir()
	for _, c := range []string{"mysqldump", "mysql"} {
		if err := os.WriteFile(filepath.Join(bin, c), []byte("#!/bin/sh\necho \"ERROR 1045: Access denied\" >&2\nexit 2\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	_, one := dumpDatabaseReal("shop")
	_, all := dumpAllDatabasesReal()
	for name, err := range map[string]error{
		"dump of one database": one,
		"dump of all":          all,
		"import":               importDatabaseDumpReal([]byte("x"), logger.New("error", "text")),
	} {
		if err == nil || !strings.Contains(err.Error(), "exit status 2") {
			t.Fatalf("control: %s: %v", name, err)
		}
		t.Log("CONTROL OK")
		if !strings.Contains(err.Error(), "Access denied") {
			t.Errorf("%s\nEXPECTED: the client's reason\nACTUAL: %v\nPROBLEM CONFIRMED", name, err)
		}
	}
}
