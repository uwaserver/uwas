package admin

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/migrate"
)

func copiedSite(s *Server, host string) *config.Domain {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	for i := range s.config.Domains {
		if s.config.Domains[i].Host == host {
			d := s.config.Domains[i]
			return &d
		}
	}
	return nil
}

// F73295: the copy of a password-protected site was open to everyone, and a
// single-page app answered 404 on every address but the first.
func TestCloneKeepsHowTheSiteIsServed(t *testing.T) {
	src := t.TempDir()
	e := newHostConflictEnv(t, []config.Domain{{
		Host: "source.test", Type: "static", SPAMode: true,
		BasicAuth:  config.BasicAuthConfig{Enabled: true, Users: map[string]string{"u": "hash"}},
		TryFiles:   []string{"$uri", "/index.html"},
		IndexFiles: []string{"home.html"},
		ErrorPages: map[int]string{404: "/404.html"},
		Security:   config.SecurityConfig{IPWhitelist: []string{"10.0.0.0/8"}},
		Locations:  []config.LocationConfig{{Match: "/files/", Root: src + "/files"}, {Match: "/far/", Root: "/srv/far"}},
	}})
	target := filepath.Join(t.TempDir(), "clone")
	req := &migrate.CloneRequest{SourceDomain: "source.test", TargetDomain: "clone.test", SourceRoot: src, TargetRoot: target}
	e.s.autoCreateDomainForClone(req, &migrate.CloneResult{Status: "done"})
	d := copiedSite(e.s, "clone.test")
	if d == nil || len(d.Security.IPWhitelist) != 1 {
		t.Fatalf("control: %+v", d)
	}
	t.Log("CONTROL OK: the clone exists with the source's IP list")
	if !d.BasicAuth.Enabled || !d.SPAMode || len(d.TryFiles) != 2 || len(d.IndexFiles) != 1 || len(d.ErrorPages) != 1 {
		t.Errorf("EXPECTED: basic auth, SPA mode, try/index files and error pages as in the source\nACTUAL: %+v\nPROBLEM CONFIRMED", d)
	}
	// A path inside the source's folder now points into the copy.
	if len(d.Locations) != 2 || d.Locations[0].Root != target+"/files" || d.Locations[1].Root != "/srv/far" {
		t.Errorf("locations: %+v", d.Locations)
	}
	if s := copiedSite(e.s, "source.test"); s.Locations[0].Root != src+"/files" {
		t.Errorf("the source changed: %+v", s.Locations)
	}
}

// F73296: "+ Enter new domain" on the migration page copied the files, said
// "done" and never added the domain, so nothing served the site.
func TestMigrateToNewDomainCreatesIt(t *testing.T) {
	old := migrateFn
	t.Cleanup(func() { migrateFn = old })
	status := "done"
	var gotRoot string
	migrateFn = func(r migrate.MigrateRequest) *migrate.MigrateResult {
		gotRoot = r.LocalRoot
		_ = os.MkdirAll(r.LocalRoot, 0o755)
		_ = os.WriteFile(filepath.Join(r.LocalRoot, "index.php"), []byte("x"), 0o644)
		return &migrate.MigrateResult{Status: status, Domain: r.Domain}
	}
	e := newHostConflictEnv(t, []config.Domain{{Host: "old.test", Type: "static"}})
	post := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/v1/migrate", strings.NewReader(body))
		e.s.handleMigrate(rec, withAdminContext(r))
		return rec.Code, rec.Body.String()
	}
	if code, body := post(`{"source_host":"h","source_path":"/x","domain":"old.test"}`); code != 200 {
		t.Fatalf("control: %d %s", code, body)
	}
	t.Log("CONTROL OK: an existing domain migrates")
	code, body := post(`{"source_host":"h","source_path":"/x","domain":"New.test","create_domain":true}`)
	d := copiedSite(e.s, "new.test")
	want := filepath.Join(e.s.config.Global.WebRoot, "new.test", "public_html")
	if code != 200 || d == nil || d.Type != "php" || d.Root != want || gotRoot != want {
		t.Fatalf("EXPECTED: new.test is migrated and added\nACTUAL: %d %s domain=%+v\nPROBLEM CONFIRMED", code, strings.TrimSpace(body), d)
	}
	for _, bad := range []string{"new.test", "www.old.test", "../x", ""} {
		if code, _ := post(`{"source_host":"h","source_path":"/x","domain":"` + bad + `","create_domain":true}`); code != 400 {
			t.Errorf("%q accepted: %d", bad, code)
		}
	}
	// Files already there belong to somebody: rsync --delete would remove them.
	kept := filepath.Join(e.s.config.Global.WebRoot, "used.test", "public_html", "keep")
	_ = os.MkdirAll(filepath.Dir(kept), 0o755)
	_ = os.WriteFile(kept, nil, 0o644)
	if code, _ := post(`{"source_host":"h","source_path":"/x","domain":"used.test","create_domain":true}`); code != 409 {
		t.Errorf("non-empty folder: %d", code)
	}
	// A failed copy leaves neither a site nor files that would block a retry.
	status = "error"
	post(`{"source_host":"h","source_path":"/x","domain":"fail.test","create_domain":true}`)
	if _, err := os.Stat(gotRoot); copiedSite(e.s, "fail.test") != nil || !os.IsNotExist(err) {
		t.Errorf("failed migration left something behind: %v", err)
	}
}
