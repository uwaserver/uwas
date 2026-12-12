package server

import (
	"net"
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
)

// The FastCGI handler decides where php.max_upload may be sent from the
// domains the server hands it; without that hand-off it sends the limit
// everywhere, and php-fpm keeps it for the next site's requests. Guards both
// hand-offs: at startup and on a domain change (rebuildDomainRouting, which a
// reload and every panel domain change run).
func TestMaxUploadSharedAddressWiring(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	params := make(chan map[string]string, 4)
	go func() {
		_ = fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			params <- fcgi.ProcessEnv(r)
			w.WriteHeader(http.StatusOK)
		}))
	}()
	addr := "tcp:" + ln.Addr().String()

	php := func(host string, maxUpload config.ByteSize, fpm string) config.Domain {
		return config.Domain{
			Host: host, Type: "php", Root: t.TempDir(),
			SSL: config.SSLConfig{Mode: "off"},
			PHP: config.PHPConfig{FPMAddress: fpm, MaxUpload: maxUpload, IndexFiles: []string{"index.php"}},
		}
	}
	a := php("a.test", 64*config.MB, addr)
	cfg := &config.Config{
		Global: config.GlobalConfig{
			WorkerCount: "1", LogLevel: "error", LogFormat: "text",
			HTTPListen: ":18392", HTTPSListen: ":18393",
		},
		Domains: []config.Domain{a, php("b.test", 0, addr)},
	}
	s := New(cfg, logger.New("error", "text"))
	if s.phpMgr != nil {
		t.Cleanup(s.phpMgr.StopAll)
	}

	var mu sync.Mutex
	serve := func() string {
		mu.Lock()
		defer mu.Unlock()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/upload.php", strings.NewReader(""))
		ctx := router.AcquireContext(rec, req)
		defer router.ReleaseContext(ctx)
		ctx.DocumentRoot = a.Root
		ctx.ResolvedPath = a.Root + "/upload.php"
		s.php.ServeWith(ctx, &a, addr, nil)
		select {
		case p := <-params:
			return p["PHP_ADMIN_VALUE"]
		case <-time.After(5 * time.Second):
			t.Fatal("the FastCGI responder received no request")
			return ""
		}
	}

	if got := serve(); strings.Contains(got, "upload_max_filesize") {
		t.Fatalf("at startup, max_upload sent on an address b.test shares: %q", got)
	}

	// b.test moves elsewhere: a.test is now alone on its address.
	s.rebuildDomainRouting([]config.Domain{a, php("b.test", 0, "unix:/run/php/elsewhere.sock")}, nil)
	if got := serve(); !strings.Contains(got, "upload_max_filesize = 67108864") {
		t.Fatalf("after a domain change, max_upload not sent on an address of its own: %q", got)
	}
}
