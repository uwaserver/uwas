package files

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/cronjob"
)

type testFileDeps struct {
	root string
	pin  bool
}

func (d testFileDeps) RequireAdmin(http.ResponseWriter, *http.Request) bool { return true }
func (d testFileDeps) RequirePin(w http.ResponseWriter, _ *http.Request) bool {
	if !d.pin {
		http.Error(w, `{"error":"pin_required"}`, http.StatusForbidden)
	}
	return d.pin
}
func (d testFileDeps) RequireDomainAccess(http.ResponseWriter, *http.Request, string, string) bool {
	return true
}
func (d testFileDeps) CanAccessDomain(*http.Request, string) bool      { return true }
func (d testFileDeps) CronMonitor() *cronjob.Monitor                   { return nil }
func (d testFileDeps) RecordAudit(*http.Request, string, string, bool) {}
func (d testFileDeps) ParsePagination(*http.Request) (int, int)        { return 50, 0 }
func (d testFileDeps) LogInfo(string, ...any)                          {}
func (d testFileDeps) Domains() []config.Domain {
	return []config.Domain{{Host: "example.com", Root: d.root}}
}
func (d testFileDeps) WebRoot() string            { return filepath.Dir(d.root) }
func (d testFileDeps) AppsManager() *apps.Manager { return nil }
func (d testFileDeps) AuthEnabled() bool          { return false }

// F72742: Handler.Delete must enforce RequirePin before deleting files.
func TestDeleteRequiresPin(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := New(testFileDeps{root: dir, pin: false})
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/files/example.com/delete?path=victim.txt", nil)
	req.SetPathValue("domain", "example.com")
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("Delete without PIN status = %d, want 403", rec.Code)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("victim file should not be deleted when PIN fails: %v", err)
	}
}
