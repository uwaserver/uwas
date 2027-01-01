//go:build unix

package database

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// F73241: the import ran the MySQL client in every container, so an exported
// PostgreSQL database could not be imported again. The fake docker runs the
// real script with only the named clients on PATH.
func TestDockerDBImportUsesTheEnginesClient(t *testing.T) {
	saveDockerHook(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	run := func(image, dump string, clients ...string) (string, error) {
		dir := t.TempDir()
		got := filepath.Join(dir, "got")
		for _, c := range clients {
			script := "#!" + sh + "\n{ echo " + c + " \"$@\"; while IFS= read -r l; do printf '%s\\n' \"$l\"; done; } > " + got + "\n"
			if err := os.WriteFile(filepath.Join(dir, c), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		dockerExecCommandFn = func(_ string, args ...string) *exec.Cmd {
			if args[0] != "exec" {
				return exec.Command(sh, "-c", "echo "+image)
			}
			cmd := exec.Command(sh, args[slices.Index(args, "-c"):]...)
			cmd.Env = []string{"PATH=" + dir, "MYSQL_ROOT_PASSWORD=x"}
			return cmd
		}
		err := DockerDBImport("c1", "shop", []byte(dump))
		out, _ := os.ReadFile(got)
		return string(out), err
	}
	const pgDump = "\\restrict k\nCREATE SCHEMA app;\nCREATE TABLE app.t(id int);\n\\unrestrict k\n"
	for _, tc := range []struct{ image, dump, client, want string }{
		{"mariadb:11", "CREATE TABLE t(id INT);\n", "mariadb", "mariadb --binary-mode -u root -px shop\n"},
		{"mysql:8", "CREATE TABLE t(id INT);\n", "mysql", "mysql --binary-mode -u root -px shop\n"},
		{"postgres:16-alpine", pgDump, "psql", "psql -X -q -1 -U postgres -v ON_ERROR_STOP=1 -d shop -f - -c " + pgTakeOwnershipSQL + "\n"},
	} {
		got, err := run(tc.image, tc.dump, tc.client)
		if err != nil || got != tc.want+tc.dump {
			t.Errorf("%s\nEXPECTED: %q\nACTUAL: %q, %v\nPROBLEM CONFIRMED", tc.image, tc.want+tc.dump, got, err)
		} else {
			t.Log("CONTROL OK")
		}
	}
	// As for MySQL (#153): a dump that picks its own database is refused.
	for _, line := range []string{`\connect old`, `\c old`, `\connect -reuse-previous=on "dbname='old'"`} {
		if got, err := run("postgres:16", line+"\nCREATE TABLE t(id int);\n", "psql"); !errors.Is(err, ErrInvalidInput) || got != "" {
			t.Errorf("%s: err = %v, client got %q; want a refusal", line, err, got)
		}
	}
	if _, err := run("postgres:16", "\\connect shop\nSELECT 1;\n", "psql"); err != nil {
		t.Errorf("a dump that connects to the chosen database: %v", err)
	}
	if _, err := run("mysql:8", "USE `old`;\n", "mysql"); !strings.Contains(errText(err), "targets database") {
		t.Errorf("MySQL dump for another database: %v", err)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
