package admin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// ownFileServer loads a config whose domains live in the given domains.d
// files; reload does what the server does: load the config from disk again.
func ownFileServer(t *testing.T, files map[string]string) *Server {
	t.Helper()
	dir := t.TempDir()
	web := filepath.Join(dir, "www")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "uwas.yaml")
	if err := os.WriteFile(cfgPath, []byte("global:\n  web_root: "+web+"\n  log_level: error\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "domains.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, "domains.d", name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("setup load: %v", err)
	}
	s := testServerFromConfig(t, cfg)
	s.configPath = cfgPath
	s.reloadFn = func() error {
		next, err := config.Load(cfgPath)
		if err != nil {
			return err
		}
		s.configMu.Lock()
		s.config.Domains = next.Domains
		s.configMu.Unlock()
		return nil
	}
	return s
}

func ownFileSite(host, extra string) string {
	return "host: " + host + "\ntype: redirect\nredirect:\n  target: https://target.example\nssl:\n  mode: \"off\"\n" + extra
}

func ownFileDo(s *Server, method, url, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, strings.NewReader(body))
	r = r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: "a", Username: "root", Role: auth.RoleAdmin, Enabled: true}))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, r)
	return rec
}

func ownFileRawPut(s *Server, host, content string) (int, string) {
	rec := ownFileDo(s, http.MethodPut, "/api/v1/config/domains/"+host+"/raw", fmt.Sprintf(`{"content":%q}`, content))
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// F73150: the raw editor always wrote <host>.yaml. A domain stored under
// another file name was then defined twice, so every save was refused with 500
// "duplicate host" - including the second save after a rename made in the same
// editor, which leaves the domain in the file of its old name.
func TestRawEditorSavesDomainStoredUnderAnotherFileName(t *testing.T) {
	const cache = "cache:\n  enabled: true\n"
	s := ownFileServer(t, map[string]string{
		"plain.example.yaml": ownFileSite("plain.example", ""),
		"site1.yaml":         "# front page\n" + ownFileSite("named.example", ""),
		"ext.example.yml":    ownFileSite("ext.example", ""),
		"old.example.yaml":   ownFileSite("old.example", ""),
	})
	if code, body := ownFileRawPut(s, "plain.example", ownFileSite("plain.example", cache)); code != http.StatusOK {
		t.Fatalf("control: %d %s", code, body)
	}
	t.Log("CONTROL OK")

	for _, host := range []string{"named.example", "ext.example"} {
		code, body := ownFileRawPut(s, host, ownFileSite(host, cache))
		t.Logf("%s: EXPECTED: 200 ACTUAL: %d %s", host, code, body)
		if code != http.StatusOK {
			t.Errorf("%s: raw save = %d %s", host, code, body)
		}
	}
	if code, body := ownFileRawPut(s, "old.example", ownFileSite("new.example", "")); code != http.StatusOK {
		t.Fatalf("rename: %d %s", code, body)
	}
	code, body := ownFileRawPut(s, "new.example", ownFileSite("new.example", cache))
	t.Logf("save after rename: EXPECTED: 200 ACTUAL: %d %s", code, body)
	if code != http.StatusOK {
		t.Errorf("save after rename = %d %s", code, body)
	}
	if got := domainFileTestReload(t, s.configPath); got != "[ext.example named.example new.example plain.example]" {
		t.Errorf("reload = %s", got)
	}
	// The editor shows the file it saves, comments included.
	s2 := ownFileServer(t, map[string]string{"site1.yaml": "# front page\n" + ownFileSite("named.example", "")})
	if out := ownFileDo(s2, http.MethodGet, "/api/v1/config/domains/named.example/raw", "").Body.String(); !strings.Contains(out, "# front page") {
		t.Errorf("raw view does not show the stored file: %s", out)
	}
}

// F73151: a raw-editor rename leaves new.example in old.example.yaml. Adding a
// site under the old name then wrote both domains to that one file, and the
// next start had lost the renamed site.
func TestPersistKeepsDomainWhoseFileNameAnotherHostTakes(t *testing.T) {
	t.Setenv("OWNFILE_TARGET", "https://secret.example")
	s := ownFileServer(t, map[string]string{
		"old.example.yaml":  strings.Replace(ownFileSite("new.example", ""), "https://target.example", "${OWNFILE_TARGET}", 1),
		"site1.yaml":        ownFileSite("named.example", ""),
		"other.example.yml": ownFileSite("other.example", ""),
	})
	if err := s.persistConfig(); err != nil {
		t.Fatal(err)
	}
	if got := domainFileTestReload(t, s.configPath); got != "[named.example new.example other.example]" {
		t.Fatalf("control: reload = %s", got)
	}
	t.Log("CONTROL OK")

	rec := ownFileDo(s, http.MethodPost, "/api/v1/domains",
		`{"host":"old.example","type":"redirect","redirect":{"target":"https://8.8.8.8"},"ssl":{"mode":"off"}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	const want = "[named.example new.example old.example other.example]"
	got := domainFileTestReload(t, s.configPath)
	t.Logf("EXPECTED: %s\nACTUAL:   %s", want, got)
	if got != want {
		t.Errorf("after a restart = %s, want %s", got, want)
	}
	// Moving the file keeps the ${VAR} reference the operator wrote, and a
	// second save changes nothing.
	if err := s.persistConfig(); err != nil {
		t.Fatal(err)
	}
	if got := domainFileTestReload(t, s.configPath); got != want {
		t.Errorf("after a second save = %s, want %s", got, want)
	}
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(s.configPath), "domains.d", "new.example.yaml"))
	if !strings.Contains(string(b), "${OWNFILE_TARGET}") {
		t.Errorf("moved file lost its ${VAR} reference: %q", b)
	}
}

// F73152: php.ini overrides of a domain stored under another file name were
// not saved: only <host>.yaml was looked at.
func TestPHPOverridesSavedForDomainStoredUnderAnotherFileName(t *testing.T) {
	s := ownFileServer(t, map[string]string{
		"plain.example.yaml": ownFileSite("plain.example", ""),
		"site1.yaml":         ownFileSite("named.example", ""),
		"ext.example.yml":    ownFileSite("ext.example", ""),
	})
	s.phpMgr = phpmanager.New(testLogger(t))
	t.Cleanup(s.phpMgr.StopAll)
	if err := s.persistDomainPHPOverridesErr("plain.example"); err != nil {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK")
	for _, host := range []string{"named.example", "ext.example"} {
		s.phpMgr.RegisterExistingDomain(host, "8.3", "unix:/run/php/x.sock", t.TempDir(), nil)
		if err := s.phpMgr.SetDomainConfig(host, "memory_limit", "512M"); err != nil {
			t.Fatal(err)
		}
		err := s.persistDomainPHPOverridesErr(host)
		t.Logf("%s: EXPECTED: <nil> ACTUAL: %v", host, err)
		if err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}
	if got := domainFileTestReload(t, s.configPath); got != "[ext.example named.example plain.example]" {
		t.Errorf("reload = %s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(s.configPath), "domains.d", "site1.yaml")); !strings.Contains(string(b), "512M") {
		t.Errorf("override not in the domain's file: %s", b)
	}
	if err := s.persistDomainPHPOverridesErr("ghost.example"); err == nil {
		t.Error("unknown domain: want an error")
	}
}

// F73157: refused raw edits were audited, a successful one and one rolled back
// after a failed reload were not.
func TestRawEditorSaveIsAudited(t *testing.T) {
	s := ownFileServer(t, map[string]string{"plain.example.yaml": ownFileSite("plain.example", "")})
	last := func() string {
		out := "none"
		for _, e := range s.auditBuf.Snapshot() {
			if e.Action == "domain.raw_update" {
				out = fmt.Sprintf("%v %s", e.Success, e.Detail)
			}
		}
		return out
	}
	bad := strings.Replace(ownFileSite("plain.example", ""), "redirect\nredirect:\n  target: https://target.example", "static\nroot: /etc", 1)
	if code, _ := ownFileRawPut(s, "plain.example", bad); code != http.StatusBadRequest || !strings.HasPrefix(last(), "false") {
		t.Fatalf("control: refused edit = %d, audit %q", code, last())
	}
	t.Log("CONTROL OK")

	if code, body := ownFileRawPut(s, "plain.example", ownFileSite("plain.example", "cache:\n  enabled: true\n")); code != http.StatusOK {
		t.Fatalf("save: %d %s", code, body)
	}
	t.Logf("saved: EXPECTED: true domain: plain.example ACTUAL: %s", last())
	if last() != "true domain: plain.example" {
		t.Errorf("successful raw save audited as %q", last())
	}
	s.reloadFn = func() error { return fmt.Errorf("boom") }
	if code, _ := ownFileRawPut(s, "plain.example", ownFileSite("plain.example", "")); code != http.StatusInternalServerError {
		t.Fatalf("failed reload: %d", code)
	}
	if got := last(); !strings.HasPrefix(got, "false") || !strings.Contains(got, "boom") {
		t.Errorf("failed reload audited as %q", got)
	}
}

// F73159: a user may manage a domain whichever way the assignment spells it
// (CanManageDomain), but the list and the health page compared the strings and
// left the site out.
func TestAssignedDomainListedInAnySpelling(t *testing.T) {
	s := ownFileServer(t, map[string]string{
		"a.yaml": ownFileSite("bücher.example", ""),
		"b.yaml": ownFileSite("shop.example", ""),
		"c.yaml": ownFileSite("foreign.example", ""),
	})
	mgr, err := auth.NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	s.SetAuthManager(mgr)
	list := func(assigned string) string {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/domains", nil)
		r = r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: "u", Username: "u", Role: auth.RoleReseller, Enabled: true, Domains: []string{assigned}}))
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, r)
		if strings.Contains(rec.Body.String(), "foreign.example") {
			t.Errorf("assignment %q lists a foreign domain", assigned)
		}
		return rec.Body.String()
	}
	if !strings.Contains(list("shop.example"), "shop.example") || strings.Contains(list("nope.example"), "example\"") {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	for assigned, host := range map[string]string{
		"xn--bcher-kva.example": "bücher.example",
		"Shop.Example":          "shop.example",
		"shop.example.":         "shop.example",
	} {
		can := mgr.CanManageDomain(&auth.User{Role: auth.RoleReseller, Domains: []string{assigned}}, host)
		got := strings.Contains(list(assigned), `"host":"`+host+`"`)
		t.Logf("assigned %q, site %q: may manage=%v EXPECTED listed: true ACTUAL: %v", assigned, host, can, got)
		if !can || !got {
			t.Errorf("assigned %q: site %q listed = %v, manageable = %v", assigned, host, got, can)
		}
	}
}

// F73159, health page: the same rule decides which sites are checked.
func TestAssignedDomainHealthCheckedInAnySpelling(t *testing.T) {
	s := ownFileServer(t, map[string]string{
		"a.yaml": ownFileSite("bücher.example", ""),
		"b.yaml": ownFileSite("shop.example", ""),
	})
	mgr, err := auth.NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	s.SetAuthManager(mgr)
	s.config.Global.HTTPListen = "127.0.0.1:1" // nothing answers: only the listing matters
	health := func(assigned string) string {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/domains/health", nil)
		r = r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: "u", Username: "u", Role: auth.RoleReseller, Enabled: true, Domains: []string{assigned}}))
		rec := httptest.NewRecorder()
		s.handleDomainHealth(rec, r)
		return rec.Body.String()
	}
	if out := health("shop.example"); !strings.Contains(out, "shop.example") || strings.Contains(out, "cher.example") {
		t.Fatalf("control: %s", out)
	}
	t.Log("CONTROL OK")
	out := health("xn--bcher-kva.example")
	t.Logf("EXPECTED: bücher.example only\nACTUAL: %s", out)
	if !strings.Contains(out, `"host":"bücher.example"`) || strings.Contains(out, "shop.example") {
		t.Errorf("health list = %s", out)
	}
}
