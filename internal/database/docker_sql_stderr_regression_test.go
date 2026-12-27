package database

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// F73215: the MariaDB/MySQL client's stderr went to /dev/null, so a failed
// statement was reported as "exit status 1 — " with no reason. The reason must
// be in the error, and a warning must not become a row of a result.
func TestDockerDBExecSQLReportsClientError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fakes")
	}
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// docker runs the real shell line, so its redirections count.
	write("docker", `if [ "$1" = inspect ]; then echo mariadb:11; exit 0; fi
shift 3
exec "$@"
`)
	write("mariadb", `sql=$(cat)
case "$sql" in
*fail*) echo "ERROR 1045 (28000): Access denied for user 'root'@'localhost'" >&2; exit 1;;
esac
echo "mariadb: Deprecated program name" >&2
echo shop
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	out, err := DockerDBExecSQL("web", "SELECT 1")
	if err != nil || out != "shop\n" {
		t.Fatalf("CONTROL FAILED: out=%q err=%v", out, err)
	}
	t.Log("CONTROL OK")
	if _, err = DockerDBExecSQL("web", "SELECT fail"); err == nil || !strings.Contains(err.Error(), "Access denied for user") {
		t.Fatalf("PROBLEM CONFIRMED\nEXPECTED: an error with the client's reason\nACTUAL:   %v", err)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
