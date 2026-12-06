package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// #172: a bad or taken clone target is refused before anything is copied.
func TestCloneRefusesBadTargetBeforeCopy(t *testing.T) {
	webRoot := t.TempDir()
	src := filepath.Join(webRoot, "src.example", "public_html")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	s := testServer()
	s.config.Global.WebRoot = webRoot
	s.config.Domains = []config.Domain{
		{Host: "src.example", Root: src, Type: "static"},
		{Host: "taken.example", Root: filepath.Join(webRoot, "taken.example", "public_html"), Type: "static"},
	}
	for _, target := range []string{"taken.example", "bad host.example", "../etc", "src.example"} {
		rec := httptest.NewRecorder()
		body := `{"source_domain":"src.example","target_domain":"` + target + `"}`
		s.handleClone(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/clone", strings.NewReader(body))))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("target %q: status = %d, want 400: %s", target, rec.Code, rec.Body.String())
		}
	}
	entries, _ := os.ReadDir(webRoot)
	if len(entries) != 1 {
		t.Fatalf("web root holds %d entries after refused clones, want only the source", len(entries))
	}
}
