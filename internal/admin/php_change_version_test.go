package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// #134: a domain moves to another PHP version in one request, keeping its
// overrides; an unknown target version leaves the old assignment in place.
func TestPHPChangeVersion(t *testing.T) {
	s := testServer()
	cfgPath := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(cfgPath, []byte("global: {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.SetConfigPath(cfgPath)
	mgr := phpmanager.New(logger.New("error", "text"))
	mgr.SetInstallationsForTesting([]phpmanager.PHPInstall{
		{Version: "8.6.1", Binary: "/nonexistent/php-cgi8.6", SAPI: "cgi-fcgi"},
		{Version: "8.7.0", Binary: "/nonexistent/php-cgi8.7", SAPI: "cgi-fcgi"},
	})
	s.SetPHPManager(mgr)
	s.config.Domains = []config.Domain{{Host: "a.example", Type: "php", Root: t.TempDir()}}
	if _, err := mgr.AssignDomainWithRoot("a.example", "8.6.1", s.config.Domains[0].Root); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetDomainConfig("a.example", "memory_limit", "256M"); err != nil {
		t.Fatal(err)
	}

	put := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/php/domains/a.example/version", strings.NewReader(body))
		req.SetPathValue("domain", "a.example")
		s.handlePHPDomainChangeVersion(rec, withAdminContext(req))
		return rec
	}
	version := func() string {
		for _, d := range mgr.GetDomainInstances() {
			if d.Domain == "a.example" {
				return d.Version
			}
		}
		return ""
	}

	if rec := put(`{"version":"9.9"}`); rec.Code != http.StatusConflict {
		t.Fatalf("unknown version = %d %s", rec.Code, rec.Body.String())
	}
	if v := version(); v != "8.6.1" {
		t.Fatalf("after a failed change the domain is on %q, want 8.6.1", v)
	}
	if rec := put(`{"version":"8.7.0"}`); rec.Code != http.StatusOK {
		t.Fatalf("change = %d %s", rec.Code, rec.Body.String())
	}
	if v := version(); v != "8.7.0" {
		t.Fatalf("version after change = %q", v)
	}
	if got := mgr.GetDomainConfig("a.example")["memory_limit"]; got != "256M" {
		t.Fatalf("override after change = %q, want 256M", got)
	}
	if s.config.Domains[0].PHP.FPMAddress == "" {
		t.Fatal("fpm_address not updated")
	}
}
