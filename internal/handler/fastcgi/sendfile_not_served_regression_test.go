package fastcgi

import (
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
	"github.com/uwaserver/uwas/pkg/fastcgi"
)

// F73857: a script that hands a download to the server sends no body of its
// own. When the file cannot be served that must not look like an empty success.
func TestUnservableFileWithoutBodyIsNotFound(t *testing.T) {
	root := t.TempDir()
	for name, c := range map[string]struct {
		header, body string
		want         int
	}{
		"missing file, html":     {"X-Accel-Redirect: /missing.pdf\r\nContent-Type: text/html", "", 404},
		"missing file, pdf":      {"X-Accel-Redirect: /missing.pdf\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment", "", 404},
		"missing sendfile":       {"X-Sendfile: " + filepath.Join(root, "missing.pdf") + "\r\nContent-Type: text/html", "", 404},
		"outside the root":       {"X-Sendfile: /etc/passwd\r\nContent-Type: text/html", "", 404},
		"traversal":              {"X-Sendfile: ../etc/passwd\r\nContent-Type: text/html", "", 404},
		"PHP's own fallback":     {"X-Accel-Redirect: /missing.pdf\r\nContent-Type: text/html", "fallback", 200},
		"no file, no body":       {"Content-Type: text/html", "", 200},
		"status set by the page": {"Status: 403 Forbidden\r\nX-Accel-Redirect: /missing.pdf\r\nContent-Type: text/html", "", 403},
	} {
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			var wg sync.WaitGroup
			wg.Add(1)
			go mockFCGIServerCustom(t, ln, c.header+"\r\n\r\n"+c.body, "", &wg)

			h := New(logger.New("error", "text"))
			h.clients.Store(ln.Addr().String(), fastcgi.NewClient(fastcgi.PoolConfig{
				Address: "tcp:" + ln.Addr().String(), MaxIdle: 1, MaxOpen: 1,
			}))
			rec := httptest.NewRecorder()
			ctx := router.AcquireContext(rec, httptest.NewRequest("GET", "/download.php", nil))
			defer router.ReleaseContext(ctx)
			ctx.DocumentRoot, ctx.OriginalURI = root, "/download.php"
			ctx.ResolvedPath = filepath.Join(root, "download.php")
			h.Serve(ctx, &config.Domain{
				Host: "php.test", Root: root, Type: "php",
				PHP: config.PHPConfig{FPMAddress: ln.Addr().String(), IndexFiles: []string{"index.php"}},
			})
			wg.Wait()
			if rec.Code != c.want {
				t.Errorf("status %d, want %d", rec.Code, c.want)
			}
			if c.want == 200 && rec.Body.String() != c.body {
				t.Errorf("body %q, want %q", rec.Body.String(), c.body)
			}
			if c.want == 404 && (rec.Header().Get("Content-Disposition") != "" || strings.Contains(rec.Body.String(), root)) {
				t.Errorf("404 carries the download's headers or the path: %v %q", rec.Header(), rec.Body.String())
			}
		})
	}
}
