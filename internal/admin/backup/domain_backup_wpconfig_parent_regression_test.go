package backup

import (
	"archive/tar"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73045: WordPress also reads wp-config.php one directory above its own
// (wp-load.php), a common hardening. The site backup looked only in the web
// root, so it held no database and still reported success.
func TestDomainBackupFindsWPConfigAboveWebRoot(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "mysqldump"), []byte("#!/bin/sh\nfor a; do db=$a; done\necho \"-- dump of $db\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	const cfg = "<?php\ndefine('DB_NAME', 'site_db');\n"

	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
		code  int
	}{
		{"control: in the web root", map[string]string{"site/wp-load.php": "", "site/wp-config.php": cfg}, "database/site_db.sql", 201},
		{"one directory above", map[string]string{"site/wp-load.php": "", "wp-config.php": cfg}, "database/site_db.sql", 201},
		{"above, value unknown", map[string]string{"site/wp-load.php": "", "wp-config.php": "<?php define('DB_NAME', getenv('X'));"}, "", 422},
		// wp-load.php ignores a parent that is a WordPress of its own.
		{"parent is another WordPress", map[string]string{"site/wp-load.php": "", "wp-settings.php": "", "wp-config.php": cfg}, "", 201},
		{"not a WordPress", map[string]string{"site/index.html": "", "wp-config.php": cfg}, "", 201},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, store := t.TempDir(), t.TempDir()
			for n, c := range tc.files {
				p := filepath.Join(base, n)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(c), 0o640); err != nil {
					t.Fatal(err)
				}
			}
			h := newRoundTripHandler(t, store, filepath.Join(base, "site"))
			rec := httptest.NewRecorder()
			h.DomainBackup(rec, httptest.NewRequest(http.MethodPost, "/api/v1/backups/domain", strings.NewReader(`{"domain":"a.com"}`)))
			got := ""
			if m, _ := filepath.Glob(filepath.Join(store, "*.tar.gz")); len(m) == 1 {
				f, err := os.Open(m[0])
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
						break
					}
					if strings.HasPrefix(hdr.Name, "database/") {
						got = hdr.Name
					}
				}
			}
			if rec.Code != tc.code || got != tc.want {
				t.Errorf("EXPECTED: status %d, dump %q\nACTUAL: status %d, dump %q (%s)\nPROBLEM CONFIRMED", tc.code, tc.want, rec.Code, got, rec.Body.String())
			} else {
				t.Log("CONTROL OK")
			}
		})
	}
}
