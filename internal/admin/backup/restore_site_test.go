package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/database"
	"github.com/uwaserver/uwas/internal/logger"
)

type siteDeps struct {
	roundTripDeps
	roots  map[string]string
	purged []string
}

func (d *siteDeps) DomainRoot(host string) (string, bool) { r, ok := d.roots[host]; return r, ok }
func (d *siteDeps) CachePurgeByTag(tag string) int        { d.purged = append(d.purged, tag); return 1 }
func (d *siteDeps) DomainHosts() []string {
	var hosts []string
	for h := range d.roots {
		hosts = append(hosts, h)
	}
	return hosts
}

const siteBackup = "uwas-domain-blog.example.com-20260101-000000.000000001.tar.gz"

type siteEnv struct {
	deps          *siteDeps
	store, root   string
	mysqlIn, args string // what the fake mysql client was given
}

func newSiteEnv(t *testing.T) *siteEnv {
	t.Helper()
	dir := t.TempDir()
	e := &siteEnv{store: filepath.Join(dir, "store"), root: filepath.Join(dir, "www", "blog"), mysqlIn: filepath.Join(dir, "in.sql"), args: filepath.Join(dir, "args")}
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{e.store, e.root, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(bin, "mysql"), "#!/bin/sh\necho \"$@\" > '"+e.args+"'\n/bin/cat > '"+e.mysqlIn+"'\n")
	if err := os.Chmod(filepath.Join(bin, "mysql"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	for _, name := range []string{"HOST", "PORT", "USER", "PASSWORD"} {
		t.Setenv("UWAS_DB_"+name, "")
	}
	oldLocate, oldExists := locateSiteDatabase, databaseExists
	t.Cleanup(func() { locateSiteDatabase, databaseExists = oldLocate, oldExists })
	locateSiteDatabase = func(h string) (database.DockerDBContainer, bool) {
		return database.DockerDBContainer{}, h == "localhost"
	}
	databaseExists = func(string) (bool, error) { return true, nil }
	e.deps = &siteDeps{roots: map[string]string{"blog.example.com": e.root}}
	e.deps.mgr = backup.New(config.BackupConfig{Local: config.BackupLocalConfig{Path: e.store}}, logger.New("error", "text"))
	return e
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wpConf(db string) string {
	return "<?php\ndefine('DB_NAME', '" + db + "');\ndefine('DB_HOST', 'localhost');\n"
}

func siteTar(t *testing.T, entries ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e[0], Typeflag: tar.TypeReg, Size: int64(len(e[1])), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gw.Close()
	return buf.Bytes()
}

func (e *siteEnv) restore(t *testing.T, name string, archive []byte) (int, map[string]any) {
	t.Helper()
	if archive != nil {
		writeFile(t, filepath.Join(e.store, name), string(archive))
	}
	w := httptest.NewRecorder()
	New(e.deps).DomainRestore(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"`+name+`"}`)))
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", w.Body, err)
	}
	return w.Code, body
}

func read(path string) string { b, _ := os.ReadFile(path); return string(b) }

const dumpSQL = "DROP TABLE IF EXISTS `wp_posts`;\nCREATE TABLE `wp_posts` (id int);\n"

func fullSite(t *testing.T) []byte {
	return siteTar(t,
		[2]string{"site/index.php", "<?php // backup"},
		[2]string{"site/wp-config.php", wpConf("wp_blog")},
		[2]string{"site/wp-content/a.txt", "a"},
		[2]string{"config/blog.example.com.yaml", "host: evil.example.com\nroot: /etc\n"},
		[2]string{"database/wp_blog.sql", dumpSQL})
}

func TestDomainRestorePutsFilesAndDatabaseBack(t *testing.T) {
	e := newSiteEnv(t)
	live := wpConf("wp_blog") + "// current password\n"
	writeFile(t, filepath.Join(e.root, "wp-config.php"), live)
	writeFile(t, filepath.Join(e.root, "index.php"), "broken")
	writeFile(t, filepath.Join(e.root, "index.html"), "<p>Site is ready. Upload your files via SFTP or</p>")

	code, body := e.restore(t, siteBackup, fullSite(t))
	if code != http.StatusOK || body["domain"] != "blog.example.com" || body["database"] != "wp_blog" || body["kept_wp_config"] != true || body["skipped"] != nil {
		t.Fatalf("%d %v", code, body)
	}
	if got := read(filepath.Join(e.root, "index.php")); got != "<?php // backup" {
		t.Errorf("index.php = %q", got)
	}
	if got := read(filepath.Join(e.root, "wp-content/a.txt")); got != "a" {
		t.Errorf("a.txt = %q", got)
	}
	if got := read(filepath.Join(e.root, "wp-config.php")); got != live {
		t.Errorf("the working wp-config.php was replaced: %q", got)
	}
	if _, err := os.Stat(filepath.Join(e.root, "index.html")); err == nil {
		t.Error("the placeholder page still hides the restored site")
	}
	if got := read(e.mysqlIn); got != dumpSQL {
		t.Errorf("imported %q", got)
	}
	if got := strings.TrimSpace(read(e.args)); got != "--binary-mode wp_blog" {
		t.Errorf("mysql arguments %q", got)
	}
	if len(e.deps.purged) != 1 || e.deps.purged[0] != "site:blog.example.com" {
		t.Errorf("purged %v", e.deps.purged)
	}
}

func TestDomainRestoreOfLostSite(t *testing.T) {
	e := newSiteEnv(t)
	if err := os.RemoveAll(e.root); err != nil {
		t.Fatal(err)
	}
	given := ""
	oldOwned, oldGive := ownedByRoot, giveToWebServer
	defer func() { ownedByRoot, giveToWebServer = oldOwned, oldGive }()
	ownedByRoot = func(string) bool { return true }
	giveToWebServer = func(dir string) error {
		if _, err := os.Stat(filepath.Join(dir, "index.php")); err == nil {
			t.Error("the root was handed over after the files, which took root as owner")
		}
		given = dir
		return nil
	}
	code, body := e.restore(t, siteBackup, fullSite(t))
	if code != http.StatusOK || body["kept_wp_config"] != nil {
		t.Fatalf("%d %v", code, body)
	}
	if got := read(filepath.Join(e.root, "wp-config.php")); got != wpConf("wp_blog") {
		t.Errorf("wp-config.php = %q", got)
	}
	if given != e.root {
		t.Errorf("handed over %q", given)
	}
}

// Every refusal must come before the first write.
func TestDomainRestoreRefusals(t *testing.T) {
	good := func(t *testing.T) []byte { return fullSite(t) }
	for name, tc := range map[string]struct {
		file    string
		archive func(*testing.T) []byte
		setup   func(*testing.T, *siteEnv)
		code    int
		want    string
	}{
		"unknown domain": {file: strings.Replace(siteBackup, "blog", "gone", 1), archive: good, code: 400, want: "add the domain first"},
		"full backup":    {file: "uwas-backup-20260101-000000.tar.gz", archive: good, code: 400, want: "no domain"},
		"missing":        {file: siteBackup, code: 404, want: "not found"},
		"cut off": {file: siteBackup, code: 500, want: "nothing was restored",
			archive: func(t *testing.T) []byte { b := fullSite(t); return b[:len(b)-6] }},
		"database of another site": {file: siteBackup, archive: good, code: 422, want: "also used by shop.example.com",
			setup: func(t *testing.T, e *siteEnv) {
				shop := filepath.Join(filepath.Dir(e.root), "shop")
				writeFile(t, filepath.Join(shop, "wp-config.php"), wpConf("wp_blog"))
				e.deps.roots["shop.example.com"] = shop
			}},
		"system database": {file: siteBackup, code: 422, want: "system database",
			archive: func(t *testing.T) []byte {
				return siteTar(t, [2]string{"site/index.php", "x"}, [2]string{"site/wp-config.php", wpConf("mysql")}, [2]string{"database/mysql.sql", "x"})
			}},
		"no such database": {file: siteBackup, archive: good, code: 422, want: "does not exist",
			setup: func(*testing.T, *siteEnv) { databaseExists = func(string) (bool, error) { return false, nil } }},
		"remote server": {file: siteBackup, archive: good, code: 422, want: "cannot restore to",
			setup: func(t *testing.T, e *siteEnv) {
				writeFile(t, filepath.Join(e.root, "wp-config.php"), strings.Replace(wpConf("wp_blog"), "localhost", "db.example.net", 1))
			}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSiteEnv(t)
			writeFile(t, filepath.Join(e.root, "index.php"), "live")
			if tc.setup != nil {
				tc.setup(t, e)
			}
			var archive []byte
			if tc.archive != nil {
				archive = tc.archive(t)
			}
			code, body := e.restore(t, tc.file, archive)
			if msg, _ := body["error"].(string); code != tc.code || !strings.Contains(msg, tc.want) {
				t.Errorf("%d %v, want %d %q", code, body, tc.code, tc.want)
			}
			if got := read(filepath.Join(e.root, "index.php")); got != "live" {
				t.Errorf("index.php changed to %q", got)
			}
			if got := read(e.mysqlIn); got != "" {
				t.Errorf("imported %q", got)
			}
		})
	}
}

func TestDomainRestoreHostileArchive(t *testing.T) {
	e := newSiteEnv(t)
	writeFile(t, filepath.Join(e.root, "wp-config.php"), wpConf("wp_blog"))
	code, body := e.restore(t, siteBackup, siteTar(t,
		[2]string{"site/index.php", "ok"},
		[2]string{"site/../escaped.txt", "x"},
		[2]string{"certs/a.pem", "x"},
		[2]string{"database/wp_blog.sql", "USE `other`;\nDROP TABLE t;\n"}))
	if msg, _ := body["error"].(string); code != 500 || !strings.Contains(msg, "the files were restored, but the database wp_blog was not") {
		t.Errorf("%d %v", code, body)
	}
	if got := read(e.mysqlIn); got != "" {
		t.Errorf("a dump for another database was imported: %q", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.root), "escaped.txt")); err == nil {
		t.Error("a file was written outside the web root")
	}
}

func TestDomainRestoreSavesTheSiteFirst(t *testing.T) {
	restore := func(e *siteEnv) (int, map[string]any) {
		w := httptest.NewRecorder()
		New(e.deps).DomainRestore(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"`+siteBackup+`","backup_first":true}`)))
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body
	}
	e := newSiteEnv(t)
	writeFile(t, filepath.Join(e.store, siteBackup), string(siteTar(t, [2]string{"site/index.html", "old"})))
	writeFile(t, filepath.Join(e.root, "index.html"), "live")
	code, body := restore(e)
	saved, _ := body["saved_as"].(string)
	if code != http.StatusOK || !backup.SiteArchiveIsFor(saved, "blog.example.com") {
		t.Fatalf("%d %v", code, body)
	}
	if got := read(filepath.Join(e.root, "index.html")); got != "old" {
		t.Errorf("index.html = %q", got)
	}
	// The saved archive holds the site from before the restore.
	if code, body := e.restore(t, saved, nil); code != http.StatusOK || read(filepath.Join(e.root, "index.html")) != "live" {
		t.Errorf("undo: %d %v", code, body)
	}

	// No client for the dump: the site cannot be saved, so it is not touched.
	writeFile(t, filepath.Join(e.root, "wp-config.php"), wpConf("wp_blog"))
	code, body = restore(e)
	if msg, _ := body["error"].(string); code != 422 || !strings.Contains(msg, "could not be backed up first") {
		t.Errorf("%d %v", code, body)
	}
	if got := read(filepath.Join(e.root, "index.html")); got != "live" {
		t.Errorf("index.html = %q after a refused restore", got)
	}
}
