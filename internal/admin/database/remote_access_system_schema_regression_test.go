package database

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73686: "remote access" to the schema mysql gave a remote account the grant
// tables; every other database action refuses the system schemas.
func TestRemoteAccessRefusesSystemSchemas(t *testing.T) {
	bin := t.TempDir()
	seen := filepath.Join(bin, "sql")
	// Knows no account and stops at CREATE USER, so nothing goes on to the config.
	script := "#!/bin/sh\nsql=$(cat)\nprintf '%s\\n' \"$sql\" >> \"$FAKE_SQL\"\ncase \"$sql\" in *'CREATE USER'*) exit 1;; *SCHEMATA*) echo shop;; *) echo 0;; esac\n"
	for _, n := range []string{"mariadb", "mysql"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "chown"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("FAKE_SQL", seen)
	call := func(body string) (int, string) {
		_ = os.Remove(seen)
		rec := httptest.NewRecorder()
		New(&guardDeps{}).RemoteAccess(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		sql, _ := os.ReadFile(seen)
		return rec.Code, string(sql)
	}
	if code, sql := call(`{"user":"rem","password":"p","database":"shop"}`); code != 500 || !strings.Contains(sql, "GRANT ALL PRIVILEGES ON `shop`") {
		t.Fatalf("control: %d %s", code, sql)
	}
	for _, body := range []string{
		`{"user":"rem","password":"p","database":"mysql"}`,
		`{"user":"rem","password":"p","database":" MySQL "}`,
		`{"user":"root","password":"p"}`,
	} {
		if code, sql := call(body); code != 400 || strings.Contains(sql, "CREATE USER") {
			t.Errorf("%s: %d, SQL %q; want 400 and none", body, code, sql)
		}
	}
}
