//go:build unix

package database

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F72923: the export ran the MySQL dump clients in every container, so a
// PostgreSQL database could be created and listed but not exported. The fake
// docker runs the real script with only the named clients on PATH.
func TestDockerDBExportUsesTheEnginesClient(t *testing.T) {
	saveDockerHook(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	export := func(db string, clients ...string) (string, error) {
		dir := t.TempDir()
		for _, c := range clients {
			script := "#!" + sh + "\necho " + c + " \"$@\"\n"
			if err := os.WriteFile(filepath.Join(dir, c), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		dockerExecCommandFn = func(_ string, args ...string) *exec.Cmd {
			cmd := exec.Command(sh, "-c", args[len(args)-1])
			cmd.Env = []string{"PATH=" + dir, "MYSQL_ROOT_PASSWORD=x"}
			return cmd
		}
		out, err := DockerDBExport("c1", db)
		return strings.TrimSpace(out), err
	}
	for _, tc := range []struct {
		db      string
		clients []string
		want    string
	}{
		{"shop", []string{"mariadb-dump", "mysqldump"}, "mariadb-dump -u root -px --single-transaction --routines --events --triggers shop"},
		{"shop", []string{"mysqldump"}, "mysqldump -u root -px --single-transaction --routines --events --triggers shop"},
		{"shop", []string{"pg_dump", "pg_dumpall"}, "pg_dump -U postgres --clean --if-exists shop"},
		{"--all-databases", []string{"pg_dump", "pg_dumpall"}, "pg_dumpall -U postgres"},
	} {
		if got, err := export(tc.db, tc.clients...); err != nil || got != tc.want {
			t.Errorf("%s with %v: got %q, %v; want %q", tc.db, tc.clients, got, err, tc.want)
		}
	}
	if _, err := export("shop"); err == nil {
		t.Error("a container without any dump client must report an error")
	}
}
