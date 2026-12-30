package fastcgi

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
)

// F73851: PHP in another container or on another host has no .tmp in the site
// unless somebody creates it. Uploads then fail and PHP gets bodies over 16 KB
// empty (checked with PHP 8.3 php-fpm), and nothing in the UWAS log said why.
func TestMissingTmpIsLogged(t *testing.T) {
	addr := oneWorkerFPM(t, 1)
	root := t.TempDir()
	var warned []string
	h := New(logger.New("error", "text"))
	h.warnNoTmp = func(host, dir string) { warned = append(warned, host+" "+dir) }
	domain := &config.Domain{Host: "php.test", Root: root, Type: "php", PHP: config.PHPConfig{FPMAddress: addr, IndexFiles: []string{"index.php"}}}
	post := func(size int, contentType string) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/a.php", strings.NewReader(strings.Repeat("x", size)))
		req.Header.Set("Content-Type", contentType)
		ctx := router.AcquireContext(rec, req)
		defer router.ReleaseContext(ctx)
		ctx.DocumentRoot, ctx.ResolvedPath, ctx.OriginalURI = root, filepath.Join(root, "a.php"), "/a.php"
		h.Serve(ctx, domain)
		if rec.Code != 200 {
			t.Fatalf("status %d", rec.Code)
		}
	}
	post(100, "application/json")
	if len(warned) != 0 {
		t.Fatalf("control: a small body needs no file: %v", warned)
	}
	post(20<<10, "application/json")
	post(100, "multipart/form-data; boundary=x")
	want := "php.test " + filepath.Join(root, ".tmp")
	if len(warned) != 1 || warned[0] != want {
		t.Fatalf("warned %q, want once %q", warned, want)
	}
	if err := os.Mkdir(filepath.Join(root, ".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.SetDomains([]config.Domain{*domain}) // a change warns again, if it is still missing
	post(20<<10, "application/json")
	if len(warned) != 1 {
		t.Fatalf("warned with .tmp there: %v", warned)
	}
}
