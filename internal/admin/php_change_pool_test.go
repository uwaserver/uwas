package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// #127: POST /api/v1/php/domains/{domain}/pool moves a domain between the
// shared system pool and a worker of its own, keeping version and overrides,
// and restores the old assignment when the new worker cannot start.
func TestPHPChangePool(t *testing.T) {
	// A worker that keeps running, so the crash monitor does not restart it
	// while the test reads the config.
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep binary")
	}
	worker := filepath.Join(t.TempDir(), "php-cgi")
	if err := os.WriteFile(worker, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := testServer()
	cfgPath := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(cfgPath, []byte("global: {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.SetConfigPath(cfgPath)
	mgr := phpmanager.New(logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)
	mgr.SetInstallationsForTesting([]phpmanager.PHPInstall{
		{Version: "8.6.1", Binary: "/nonexistent/php-cgi8.6", SAPI: "cgi-fcgi"},
		{Version: "8.7.0", Binary: worker, SAPI: "cgi-fcgi"},
	})
	s.SetPHPManager(mgr)
	s.config.Domains = []config.Domain{
		{Host: "a.example", Type: "php", Root: t.TempDir()},
		{Host: "b.example", Type: "php", Root: t.TempDir()},
		{Host: "idle.example", Type: "php", Root: t.TempDir()},
		{Host: "static.example", Type: "static", Root: t.TempDir()},
	}
	for _, d := range []struct{ host, ver string }{{"a.example", "8.6.1"}, {"b.example", "8.7.0"}} {
		if _, err := mgr.AssignDomainWithRoot(d.host, d.ver, s.config.Domains[0].Root); err != nil {
			t.Fatal(err)
		}
		if err := mgr.SetDomainConfig(d.host, "memory_limit", "256M"); err != nil {
			t.Fatal(err)
		}
	}

	// Who may call it is pinned by TestTenantIsolationMatrix (domain-scoped
	// route, php.assign).
	post := func(domain, body string, ctx func(*http.Request) *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/php/domains/"+domain+"/pool", strings.NewReader(body))
		req.SetPathValue("domain", domain)
		s.handlePHPDomainChangePool(rec, ctx(req))
		return rec
	}
	inst := func(domain string) phpmanager.DomainPHP {
		for _, d := range mgr.GetDomainInstances() {
			if d.Domain == domain {
				return d
			}
		}
		return phpmanager.DomainPHP{}
	}
	pool := func(i int) string { return s.config.Domains[i].PHP.Pool }

	for _, body := range []string{`{"pool":"own"}`, `{}`, `nope`} {
		if rec := post("b.example", body, withAdminContext); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", body, rec.Code)
		}
	}

	// The worker cannot start (no binary): the old assignment and config stay.
	if rec := post("a.example", `{"pool":"dedicated"}`, withAdminContext); rec.Code != http.StatusConflict {
		t.Fatalf("unstartable = %d %s", rec.Code, rec.Body.String())
	}
	if pool(0) != "" || mgr.DomainPoolDedicated("a.example") || inst("a.example").Version != "8.6.1" {
		t.Fatalf("rollback: pool %q flag %v inst %+v", pool(0), mgr.DomainPoolDedicated("a.example"), inst("a.example"))
	}
	if inst("a.example").ConfigOverrides["memory_limit"] != "256M" {
		t.Fatal("override lost on rollback")
	}

	rec := post("b.example", `{"pool":"dedicated"}`, withAdminContext)
	if rec.Code != http.StatusOK {
		t.Fatalf("dedicated = %d %s", rec.Code, rec.Body.String())
	}
	var got phpmanager.DomainPHP
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Dedicated || !got.DedicatedRequested || got.Version != "8.7.0" {
		t.Fatalf("response %+v (%v)", got, err)
	}
	if pool(1) != config.PHPPoolDedicated || s.config.Domains[1].PHP.FPMAddress == "" {
		t.Fatalf("config: %+v", s.config.Domains[1].PHP)
	}
	if inst("b.example").ConfigOverrides["memory_limit"] != "256M" {
		t.Fatal("override not carried over")
	}
	var persisted bool
	_ = filepath.WalkDir(filepath.Dir(cfgPath), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "pool: dedicated") {
				persisted = true
			}
		}
		return nil
	})
	if !persisted {
		t.Fatal("php.pool not persisted")
	}

	if rec := post("b.example", `{"pool":"shared"}`, withAdminContext); rec.Code != http.StatusOK {
		t.Fatalf("shared = %d %s", rec.Code, rec.Body.String())
	}
	if pool(1) != "" || mgr.DomainPoolDedicated("b.example") {
		t.Fatalf("back to shared: pool %q", pool(1))
	}

	// Unknown and non-PHP domains are refused and leave nothing behind.
	for _, d := range []string{"nope.example", "static.example"} {
		if rec := post(d, `{"pool":"dedicated"}`, withAdminContext); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d %s", d, rec.Code, rec.Body.String())
		}
		if mgr.DomainPoolDedicated(d) {
			t.Errorf("%s: flag left behind", d)
		}
	}

	// Not assigned yet: the choice is stored for the next assignment.
	if rec := post("idle.example", `{"pool":"dedicated"}`, withAdminContext); rec.Code != http.StatusOK {
		t.Fatalf("unassigned = %d %s", rec.Code, rec.Body.String())
	}
	if pool(2) != config.PHPPoolDedicated || !mgr.DomainPoolDedicated("idle.example") {
		t.Fatal("choice for an unassigned domain not stored")
	}
}
