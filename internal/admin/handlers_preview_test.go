package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/preview"
)

func newPreviewEnv(t *testing.T, httpListen string) *Server {
	t.Helper()
	s := testServerFromConfig(t, &config.Config{
		Global: config.GlobalConfig{LogLevel: "info", LogFormat: "text", HTTPListen: httpListen},
		Domains: []config.Domain{
			{Host: "shop.example.com", Type: "static", Root: t.TempDir()},
			{Host: "other.example.com", Type: "static", Root: t.TempDir()},
			{Host: "*.wild.example.com", Type: "static", Root: t.TempDir()},
			{Host: "go.example.com", Type: "redirect"},
			{Host: "cf.example.com", Type: "static", Root: t.TempDir(), Security: config.SecurityConfig{CloudflareOnly: true}},
			{Host: "mtls.example.com", Type: "static", Root: t.TempDir(), SSL: config.SSLConfig{ClientCA: "/etc/ca.pem", ClientAuth: "require"}},
		},
	})
	s.authMgr = newMockAuthManager()
	st := preview.NewStore()
	if err := st.SetPath(filepath.Join(t.TempDir(), "previews.json")); err != nil {
		t.Fatal(err)
	}
	s.SetPreviewStore(st)
	old := previewPublicIP
	previewPublicIP = func() string { return "203.0.113.7" }
	t.Cleanup(func() { previewPublicIP = old })
	return s
}

func previewDo(s *Server, method, path, body string, role auth.Role, domains ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r = r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: "u", Username: "alice", Role: role, Enabled: true, Domains: domains}))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, r)
	return rec
}

func TestPreviewLinkLifecycle(t *testing.T) {
	s := newPreviewEnv(t, "0.0.0.0:8080")

	rec := previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{"hours":2}`, auth.RoleAdmin)
	if rec.Code != http.StatusOK {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var v previewView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(v.URL, "http://p-"+v.Token+".203-0-113-7.sslip.io:8080/") || v.Domain != "shop.example.com" {
		t.Errorf("created %+v", v)
	}
	if e, st := s.previews.Lookup("p-" + v.Token + ".203-0-113-7.sslip.io:8080"); st != preview.Active || e.Domain != "shop.example.com" {
		t.Errorf("store lookup %v %+v", st, e)
	}
	if d := v.Expires.Sub(v.Created); d.Hours() != 2 {
		t.Errorf("lifetime %v", d)
	}

	// Custom base domain.
	rec = previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{"base_domain":"preview.example.net"}`, auth.RoleAdmin)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ".preview.example.net:8080/") {
		t.Errorf("custom base: %d %s", rec.Code, rec.Body.String())
	}

	rec = previewDo(s, http.MethodGet, "/api/v1/domains/shop.example.com/previews", "", auth.RoleAdmin)
	var list []previewView
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if rec.Code != http.StatusOK || len(list) != 2 {
		t.Errorf("list: %d %s", rec.Code, rec.Body.String())
	}

	if rec = previewDo(s, http.MethodDelete, "/api/v1/domains/shop.example.com/previews/"+v.Token, "", auth.RoleAdmin); rec.Code != http.StatusOK {
		t.Errorf("revoke: %d %s", rec.Code, rec.Body.String())
	}
	if _, st := s.previews.Lookup("p-" + v.Token + ".203-0-113-7.sslip.io"); st != preview.NotPreview {
		t.Errorf("revoked link still known: %v", st)
	}
}

func TestPreviewLinkRefusals(t *testing.T) {
	s := newPreviewEnv(t, ":80")
	for _, c := range []struct {
		host, body string
		want       int
	}{
		{"nope.example.com", `{}`, http.StatusNotFound},
		{"*.wild.example.com", `{}`, http.StatusBadRequest},
		{"go.example.com", `{}`, http.StatusBadRequest},
		{"cf.example.com", `{}`, http.StatusBadRequest},
		{"mtls.example.com", `{}`, http.StatusBadRequest},
		{"shop.example.com", `{"hours":169}`, http.StatusBadRequest},
		{"shop.example.com", `{"hours":-1}`, http.StatusBadRequest},
		{"shop.example.com", `{"base_domain":"bad domain/x"}`, http.StatusBadRequest},
	} {
		if rec := previewDo(s, http.MethodPost, "/api/v1/domains/"+c.host+"/preview", c.body, auth.RoleAdmin); rec.Code != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.host, c.body, rec.Code, rec.Body.String(), c.want)
		}
	}
	// Port 80 is left out of the URL.
	rec := previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{}`, auth.RoleAdmin)
	if !strings.Contains(rec.Body.String(), `.sslip.io/"`) {
		t.Errorf("port 80 URL: %s", rec.Body.String())
	}

	// A public port given for NAT / a container mapping goes into the URL.
	rec = previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{"port":18080}`, auth.RoleAdmin)
	if !strings.Contains(rec.Body.String(), `.sslip.io:18080/"`) {
		t.Errorf("public port URL: %s", rec.Body.String())
	}
	if rec = previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{"port":70000}`, auth.RoleAdmin); rec.Code != http.StatusBadRequest {
		t.Errorf("bad port: %d", rec.Code)
	}

	// No HTTP listener: nothing could serve the link.
	s2 := newPreviewEnv(t, "")
	if rec := previewDo(s2, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{}`, auth.RoleAdmin); rec.Code != http.StatusBadRequest {
		t.Errorf("no http listener: %d", rec.Code)
	}
}

func TestPreviewLinkOwnership(t *testing.T) {
	s := newPreviewEnv(t, ":80")
	// A reseller previews their own domain, not someone else's.
	if rec := previewDo(s, http.MethodPost, "/api/v1/domains/other.example.com/preview", `{}`, auth.RoleReseller, "shop.example.com"); rec.Code != http.StatusForbidden {
		t.Errorf("reseller on foreign domain: %d", rec.Code)
	}
	rec := previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{}`, auth.RoleReseller, "shop.example.com")
	if rec.Code != http.StatusOK {
		t.Fatalf("reseller on own domain: %d %s", rec.Code, rec.Body.String())
	}
	var own previewView
	_ = json.Unmarshal(rec.Body.Bytes(), &own)

	adm := previewDo(s, http.MethodPost, "/api/v1/domains/other.example.com/preview", `{}`, auth.RoleAdmin)
	var foreign previewView
	_ = json.Unmarshal(adm.Body.Bytes(), &foreign)

	// The reseller lists their own domain's links, not another domain's ...
	rec = previewDo(s, http.MethodGet, "/api/v1/domains/shop.example.com/previews", "", auth.RoleReseller, "shop.example.com")
	if !strings.Contains(rec.Body.String(), own.Token) || strings.Contains(rec.Body.String(), foreign.Token) {
		t.Errorf("reseller list: %s", rec.Body.String())
	}
	if rec = previewDo(s, http.MethodGet, "/api/v1/domains/other.example.com/previews", "", auth.RoleReseller, "shop.example.com"); rec.Code != http.StatusForbidden {
		t.Errorf("reseller listing foreign domain: %d", rec.Code)
	}
	// ... and cannot revoke another domain's link, neither under that domain
	// nor by naming it under their own.
	if rec = previewDo(s, http.MethodDelete, "/api/v1/domains/other.example.com/previews/"+foreign.Token, "", auth.RoleReseller, "shop.example.com"); rec.Code != http.StatusForbidden {
		t.Errorf("reseller revoking foreign link: %d", rec.Code)
	}
	if rec = previewDo(s, http.MethodDelete, "/api/v1/domains/shop.example.com/previews/"+foreign.Token, "", auth.RoleReseller, "shop.example.com"); rec.Code != http.StatusNotFound {
		t.Errorf("foreign token under own domain: %d", rec.Code)
	}
	if _, st := s.previews.Lookup("p-" + foreign.Token + ".203-0-113-7.sslip.io"); st != preview.Active {
		t.Errorf("foreign link revoked: %v", st)
	}
	// Only an admin chooses the DNS name a site is published under: a
	// reseller naming another customer's domain (wildcard DNS here) would
	// serve their site under it and share its cookies.
	for _, body := range []string{`{"base_domain":"other.example.com"}`, `{"base_domain":"preview.example.net"}`, `{"port":8080}`} {
		if rec = previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", body, auth.RoleReseller, "shop.example.com"); rec.Code != http.StatusForbidden {
			t.Errorf("reseller %s: %d %s", body, rec.Code, rec.Body.String())
		}
	}

	// Spellings of the host resolve to the same domain.
	if rec = previewDo(s, http.MethodPost, "/api/v1/domains/SHOP.example.com./preview", `{}`, auth.RoleReseller, "shop.example.com"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"domain":"shop.example.com"`) {
		t.Errorf("host spelling: %d %s", rec.Code, rec.Body.String())
	}
	// A read-only user cannot create one.
	if rec = previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{}`, auth.RoleUser, "shop.example.com"); rec.Code != http.StatusForbidden {
		t.Errorf("user role create: %d", rec.Code)
	}
}

// Links die with their domain: a domain added again under the same name,
// perhaps for another customer, must not inherit them.
func TestPreviewLinksDroppedWithDomain(t *testing.T) {
	s := newPreviewEnv(t, ":80")
	s.configPath = filepath.Join(t.TempDir(), "uwas.yaml")
	if err := s.persistConfig(); err != nil {
		t.Fatal(err)
	}
	var keep, gone previewView
	_ = json.Unmarshal(previewDo(s, http.MethodPost, "/api/v1/domains/other.example.com/preview", `{}`, auth.RoleAdmin).Body.Bytes(), &keep)
	_ = json.Unmarshal(previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{}`, auth.RoleAdmin).Body.Bytes(), &gone)
	if rec := previewDo(s, http.MethodDelete, "/api/v1/domains/shop.example.com?confirm=true", "", auth.RoleAdmin); rec.Code != http.StatusOK {
		t.Fatalf("delete domain: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := s.previews.Get(gone.Token); ok {
		t.Error("link of the deleted domain survived")
	}
	if _, ok := s.previews.Get(keep.Token); !ok {
		t.Error("link of another domain was dropped")
	}
	// Control: a failed delete (unknown domain) drops nothing.
	previewDo(s, http.MethodDelete, "/api/v1/domains/nope.example.com?confirm=true", "", auth.RoleAdmin)
	if _, ok := s.previews.Get(keep.Token); !ok {
		t.Error("unrelated delete dropped a link")
	}
}

// F72201: a domain deleted while a create request for it is still running
// (public IP detection makes outbound requests) must not be left with a link
// that a domain added later under the same name would inherit.
func TestPreviewCreateRacingDomainDelete(t *testing.T) {
	s := newPreviewEnv(t, ":80")
	s.configPath = filepath.Join(t.TempDir(), "uwas.yaml")
	if err := s.persistConfig(); err != nil {
		t.Fatal(err)
	}
	old := previewPublicIP
	previewPublicIP = func() string {
		previewPublicIP = old
		if rec := previewDo(s, http.MethodDelete, "/api/v1/domains/shop.example.com?confirm=true", "", auth.RoleAdmin); rec.Code != http.StatusOK {
			t.Fatalf("delete domain: %d %s", rec.Code, rec.Body.String())
		}
		return old()
	}
	if rec := previewDo(s, http.MethodPost, "/api/v1/domains/shop.example.com/preview", `{}`, auth.RoleAdmin); rec.Code != http.StatusNotFound {
		t.Errorf("create for a domain deleted meanwhile: %d %s, want 404", rec.Code, rec.Body.String())
	}
	for _, e := range s.previews.List() {
		if e.Domain == "shop.example.com" {
			t.Errorf("link stored for the deleted domain: %+v", e)
		}
	}
	// The next create, with the domain still there, works.
	if rec := previewDo(s, http.MethodPost, "/api/v1/domains/other.example.com/preview", `{}`, auth.RoleAdmin); rec.Code != http.StatusOK {
		t.Errorf("create after the race: %d %s", rec.Code, rec.Body.String())
	}
}

// F72204: a domain removed by a panel path other than delete/rename (software
// uninstall, clone rollback) loses its preview links too, so the same name
// added again is not served on an old link.
func TestPreviewLinksDroppedOnSoftwareDetach(t *testing.T) {
	s := newPreviewEnv(t, "0.0.0.0:8080")
	s.configMu.Lock()
	s.config.Domains = append(s.config.Domains, config.Domain{
		Host: "app.example.com", Type: "proxy",
		Proxy: config.ProxyConfig{Upstreams: []config.Upstream{{Address: "http://127.0.0.1:9123"}}},
	})
	s.configMu.Unlock()
	app, err := s.previews.Create("app.example.com", "203-0-113-7.sslip.io", "8080", "admin", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.previews.Create("other.example.com", "203-0-113-7.sslip.io", "8080", "admin", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	s.detachSoftwareDomain("app.example.com", 9123)

	if _, ok := s.previews.Get(app.Token); ok {
		t.Error("link of the domain the uninstall removed survived")
	}
	if _, ok := s.previews.Get(other.Token); !ok {
		t.Error("link of a domain still configured was dropped")
	}
}
