package admin

import (
	"bytes"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/migrate"
)

// F73486: a cPanel account runs on Apache, but its imported sites were added
// with .htaccess off, so their rules, access restrictions among them, did
// nothing. SSH migration and clone turn it on.
func TestCPanelImportReadsHtaccess(t *testing.T) {
	s, _ := testServerWithRoot(t)
	if rec := cpanelUploadpost(t, s, "backup", cpanelUploadarchive(t)); rec.Code != 200 {
		t.Fatalf("control: %d %s", rec.Code, rec.Body)
	}
	d := copiedSite(s, "cpanel-upload.example.com")
	if d == nil || d.Type != "php" {
		t.Fatalf("control: %+v", d)
	}
	t.Log("CONTROL OK: the site was added")
	if d.Htaccess.Mode != "import" {
		t.Errorf("EXPECTED: htaccess mode import ACTUAL: %q\nPROBLEM CONFIRMED", d.Htaccess.Mode)
	}
}

// F73487: the uploaded archive, up to 10 GB, stayed in the temp directory after
// the import. net/http removes it only from the request it created itself, and
// the login check hands the handler a copy.
func TestCPanelImportRemovesUpload(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	s, _ := testServerWithRoot(t)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("backup", "cpmove-bob.tar.gz")
	fw.Write(cpanelUploadarchive(t))
	mw.Close()
	req := withAdminContext(httptest.NewRequest("POST", "/api/v1/migrate/cpanel", &body))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	// Parsed with no memory allowance, the small archive is spooled to disk like
	// a real one over 256 MB (Go adds 10 MB for the other fields).
	if err := req.ParseMultipartForm(-10 << 20); err != nil {
		t.Fatal(err)
	}
	spooled := func() (n int) {
		entries, _ := os.ReadDir(tmp)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "multipart-") {
				n++
			}
		}
		return
	}
	if spooled() != 1 {
		t.Fatalf("control: %d spooled files", spooled())
	}
	t.Log("CONTROL OK: the upload is on disk")
	rec := httptest.NewRecorder()
	s.handleMigrateCPanel(rec, req)
	if rec.Code != 200 {
		t.Fatalf("control: import %d %s", rec.Code, rec.Body)
	}
	if n := spooled(); n != 0 {
		t.Errorf("EXPECTED: no upload left ACTUAL: %d left\nPROBLEM CONFIRMED", n)
	}
}

// F73485: a migration to a domain UWAS does not have (a typing error) copied the
// site into a guessed folder, deleting what was in it, and said "done" although
// nothing served it.
func TestMigrateToUnknownDomainIsRefused(t *testing.T) {
	old := migrateFn
	t.Cleanup(func() { migrateFn = old })
	var roots []string
	migrateFn = func(r migrate.MigrateRequest) *migrate.MigrateResult {
		roots = append(roots, r.LocalRoot)
		return &migrate.MigrateResult{Status: "done", Domain: r.Domain}
	}
	e := newHostConflictEnv(t, []config.Domain{{Host: "old.test", Type: "static", Aliases: []string{"alias.test"}}})
	post := func(body string) int {
		rec := httptest.NewRecorder()
		e.s.handleMigrate(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/migrate", strings.NewReader(body))))
		return rec.Code
	}
	if code := post(`{"source_host":"h","source_path":"/x","domain":"OLD.test"}`); code != 200 || len(roots) != 1 {
		t.Fatalf("control: %d %v", code, roots)
	}
	if code := post(`{"source_host":"h","source_path":"/x","domain":"else.test","local_root":"/srv/x"}`); code != 200 || roots[1] != "/srv/x" {
		t.Fatalf("control: an explicit folder: %d %v", code, roots)
	}
	t.Log("CONTROL OK")
	if code := post(`{"source_host":"h","source_path":"/x","domain":"odl.test"}`); code != 400 || len(roots) != 2 {
		t.Errorf("EXPECTED: 400, nothing copied ACTUAL: %d, copied to %v\nPROBLEM CONFIRMED", code, roots[2:])
	}
}

// F73488: a database password with a quote or a backslash was read from
// wp-config.php as it is escaped there, or not at all, and the clone's database
// step failed because the password was wrong.
func TestClonePasswordIsReadAsPHPReadsIt(t *testing.T) {
	read := func(define string) string {
		root := t.TempDir()
		cfg := "<?php\ndefine('DB_NAME', 'wp');\ndefine('DB_USER', 'wpu');\n" + define + "\n"
		if err := os.WriteFile(root+"/wp-config.php", []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		req := &migrate.CloneRequest{SourceRoot: root}
		if err := detectWordPressDB(req); err != nil || req.SourceDB != "wp" || req.DBUser != "wpu" {
			t.Fatalf("control: %v %+v", err, req)
		}
		return req.DBPass
	}
	if got := read(`define('DB_PASSWORD', 'plain$1');`); got != "plain$1" {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK")
	for define, want := range map[string]string{
		`define('DB_PASSWORD', 'a\'b');`:   `a'b`,
		`define('DB_PASSWORD', 'a\\b');`:   `a\b`,
		`define('DB_PASSWORD', 'a\nb\\');`: `a\nb\`,
		`define("DB_PASSWORD", "x'y");`:    `x'y`,
	} {
		if got := read(define); got != want {
			t.Errorf("%s: EXPECTED: %q ACTUAL: %q\nPROBLEM CONFIRMED", define, want, got)
		}
	}
}
