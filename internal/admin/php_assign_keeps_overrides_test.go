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

// #152: Remove -> Assign kept the domain's stored php.ini overrides in its
// config but started the new assignment from the engine defaults.
func TestPHPAssignCarriesStoredOverrides(t *testing.T) {
	s := testServer()
	cfgPath := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(cfgPath, []byte("global: {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.SetConfigPath(cfgPath)
	mgr := phpmanager.New(logger.New("error", "text"))
	mgr.SetInstallationsForTesting([]phpmanager.PHPInstall{{Version: "8.6.0", Binary: "/nonexistent/php-cgi8.6", SAPI: "cgi-fcgi"}})
	s.SetPHPManager(mgr)
	s.config.Domains = []config.Domain{{
		Host: "a.example", Type: "php", Root: t.TempDir(),
		PHP: config.PHPConfig{ConfigOverrides: map[string]string{"memory_limit": "256M", "upload_max_filesize": "64M"}},
	}}

	rec := httptest.NewRecorder()
	s.handlePHPDomainAssign(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/php/domains",
		strings.NewReader(`{"domain":"a.example","version":"8.6.0"}`))))
	if rec.Code != http.StatusCreated {
		t.Fatalf("assign = %d %s", rec.Code, rec.Body.String())
	}
	got := mgr.GetDomainConfig("a.example")
	if got["memory_limit"] != "256M" || got["upload_max_filesize"] != "64M" {
		t.Fatalf("overrides after assign = %v, want the stored ones", got)
	}
}
