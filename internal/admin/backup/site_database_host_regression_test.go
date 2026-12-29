package backup

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73550: the site backup of a WordPress whose DB_HOST names a UWAS database
// container asked this machine's server for the database: it failed, or put
// another site's database of the same name into the archive.
func TestDomainBackupTakesDatabaseFromItsServer(t *testing.T) {
	t.Setenv("UWAS_DB_HOST", "") // set, as on CI, it turns the check below off
	bin := t.TempDir()
	for name, script := range map[string]string{
		"mysqldump": "#!/bin/sh\necho '-- the own server'\n",
		"docker": `#!/bin/sh
case "$1" in
ps) echo '{"ID":"abc","Names":"uwas-db-shop","Image":"mariadb:11","Status":"Up","Ports":"127.0.0.1:3307->3306/tcp","State":"running"}';;
exec) [ "$2" = uwas-db-shop ] || exit 1; echo '-- the container';;
*) exit 1;;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")

	run := func(dbHost string) (int, string) {
		t.Helper()
		store, root := t.TempDir(), t.TempDir()
		cfg := "<?php\ndefine('DB_NAME', 'wordpress');\ndefine('DB_HOST', '" + dbHost + "');\n"
		if err := os.WriteFile(filepath.Join(root, "wp-config.php"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		h := newRoundTripHandler(t, store, root)
		rec := httptest.NewRecorder()
		h.DomainBackup(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"domain":"a.com"}`)))
		if rec.Code != http.StatusCreated {
			return rec.Code, rec.Body.String()
		}
		var info struct{ Name string }
		_ = json.Unmarshal(rec.Body.Bytes(), &info)
		f, err := os.Open(filepath.Join(store, info.Name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		for tr := tar.NewReader(gz); ; {
			hdr, err := tr.Next()
			if err != nil {
				return rec.Code, "no database"
			}
			if hdr.Name == "database/wordpress.sql" {
				b, _ := io.ReadAll(tr)
				return rec.Code, strings.TrimSpace(string(b))
			}
		}
	}

	for _, host := range []string{"localhost", "127.0.0.1", "127.0.0.1:3306", "localhost:/run/mysqld/mysqld.sock"} {
		if code, dump := run(host); code != http.StatusCreated || dump != "-- the own server" {
			t.Fatalf("control %s: %d %q", host, code, dump)
		}
	}
	if code, dump := run("127.0.0.1:3307"); code != http.StatusCreated || dump != "-- the container" {
		t.Errorf("container database: %d %q", code, dump)
	}
	if code, body := run("db.example.net"); code != http.StatusUnprocessableEntity || !strings.Contains(body, "db.example.net") {
		t.Errorf("database on another server: %d %q, want 422 naming it", code, body)
	}
}
