package wordpress

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	wp "github.com/uwaserver/uwas/internal/wordpress"
)

type testWPDeps struct {
	webRoot string
}

func (d testWPDeps) RequireDomainAccess(http.ResponseWriter, *http.Request, string, string) bool {
	return true
}
func (d testWPDeps) CanAccessDomain(*http.Request, string) bool { return true }
func (d testWPDeps) AuthorizedDomainRoot(w http.ResponseWriter, _ *http.Request, _, _ string) (string, bool) {
	http.Error(w, `{"error":"invalid domain"}`, http.StatusBadRequest)
	return "", false
}
func (d testWPDeps) DomainRoot(string) string                   { return "" }
func (d testWPDeps) GlobalWebRoot() string                      { return d.webRoot }
func (d testWPDeps) Domains() []wp.DomainInfo                   { return nil }
func (d testWPDeps) LogInfo(string, ...any)                     {}
func (d testWPDeps) RecordAudit(*http.Request, string, string, bool) {}

// F72743: Handler.Install must reject domain values that escape GlobalWebRoot.
func TestInstallRejectsDomainTraversal(t *testing.T) {
	dir := t.TempDir()
	webRoot := filepath.Join(dir, "www")
	outside := filepath.Join(dir, "evil", "public_html")
	if err := os.MkdirAll(webRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "wp-config.php"), []byte("<?php"), 0o600); err != nil {
		t.Fatal(err)
	}

	h := New(testWPDeps{webRoot: webRoot})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/wordpress/install",
		bytes.NewBufferString(`{"domain":"../evil","admin_user":"admin","admin_pass":"StrongPass123!"}`))
	rec := httptest.NewRecorder()
	h.Install(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("Install traversal status = %d (%s), want 400", rec.Code, rec.Body.String())
	}
}
