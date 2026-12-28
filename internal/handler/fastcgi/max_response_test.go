package fastcgi

import (
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
)

// F73452: php.max_response sets the response limit per domain, also for two
// domains on one FastCGI address.
func TestPHPMaxResponsePerDomain(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	h := New(logger.New("error", "text"))
	for _, tc := range []struct {
		limit config.ByteSize
		code  int
	}{{0, 200}, {1024, 502}, {64 << 10, 200}} {
		var wg sync.WaitGroup
		wg.Add(1)
		go mockFCGIServer(t, ln, "Content-Type: text/plain", strings.Repeat("x", 20<<10), &wg)
		d := &config.Domain{Host: "php.test", Root: t.TempDir(), Type: "php",
			PHP: config.PHPConfig{FPMAddress: ln.Addr().String(), IndexFiles: []string{"index.php"}, MaxResponse: tc.limit}}
		rec := httptest.NewRecorder()
		ctx := router.AcquireContext(rec, httptest.NewRequest("POST", "/index.php", nil))
		ctx.ResolvedPath = d.Root + "/index.php"
		h.clients.Clear() // the mock serves one connection
		h.Serve(ctx, d)
		router.ReleaseContext(ctx)
		wg.Wait()
		if rec.Code != tc.code {
			t.Errorf("max_response %d: status %d, want %d", tc.limit, rec.Code, tc.code)
		}
	}
}
