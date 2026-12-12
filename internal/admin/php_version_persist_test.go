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

// F72101: the PHP version the API puts a domain on is stored as php.version,
// so the next start assigns the same one (autoAssignPHP reads it).
func TestPHPVersionPersistedByAssignAndVersionChange(t *testing.T) {
	s := testServer()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "uwas.yaml")
	if err := os.WriteFile(cfgPath, []byte("global: {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.SetConfigPath(cfgPath)
	mgr := phpmanager.New(logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)
	mgr.SetInstallationsForTesting([]phpmanager.PHPInstall{
		{Version: "8.6.0", Binary: "/nonexistent/php-cgi8.6", SAPI: "cgi-fcgi"},
		{Version: "8.4.19", Binary: "/nonexistent/php-cgi8.4", SAPI: "cgi-fcgi"},
	})
	s.SetPHPManager(mgr)
	s.config.Domains = []config.Domain{{Host: "ver.example", Type: "php", Root: t.TempDir()}}
	version := func() string {
		s.configMu.RLock()
		defer s.configMu.RUnlock()
		return s.config.Domains[0].PHP.Version
	}
	persisted := func() string {
		var out string
		_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() && strings.Contains(e.Name(), "ver.example") {
				b, _ := os.ReadFile(p)
				out = string(b)
			}
			return nil
		})
		return out
	}

	rec := httptest.NewRecorder()
	s.handlePHPDomainAssign(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/php/domains",
		strings.NewReader(`{"domain":"ver.example","version":"8.6.0"}`))))
	if rec.Code != http.StatusCreated || version() != "8.6.0" {
		t.Fatalf("assign = %d %s, php.version %q", rec.Code, rec.Body, version())
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/php/domains/ver.example/version", strings.NewReader(`{"version":"8.4.19"}`))
	req.SetPathValue("domain", "ver.example")
	s.handlePHPDomainChangeVersion(rec, withAdminContext(req))
	if rec.Code != http.StatusOK || version() != "8.4.19" {
		t.Fatalf("change version = %d %s, php.version %q", rec.Code, rec.Body, version())
	}
	if !strings.Contains(persisted(), "version: 8.4.19") {
		t.Fatalf("php.version not persisted:\n%s", persisted())
	}

	// A version that cannot be assigned leaves php.version as it was.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/v1/php/domains/ver.example/version", strings.NewReader(`{"version":"9.9"}`))
	req.SetPathValue("domain", "ver.example")
	s.handlePHPDomainChangeVersion(rec, withAdminContext(req))
	if rec.Code != http.StatusConflict || version() != "8.4.19" {
		t.Fatalf("bad version = %d, php.version %q", rec.Code, version())
	}
}
