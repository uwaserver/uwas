package fastcgi

import (
	"net"
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
)

// paramsWithDomains runs one request for domain through ServeWith after
// SetDomains(others + domain, all on the responder's address) and returns the
// params the FastCGI responder received.
func paramsWithDomains(t *testing.T, domain config.Domain, others ...config.Domain) map[string]string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var (
		mu     sync.Mutex
		params map[string]string
		wg     sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		_ = fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			if params == nil {
				params = fcgi.ProcessEnv(r)
				wg.Done()
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
	}()

	addr := ln.Addr().String()
	domain.Type = "php"
	domain.PHP.FPMAddress = "tcp:" + addr
	all := []config.Domain{domain}
	for _, o := range others {
		o.Type = "php"
		if o.PHP.FPMAddress == "" {
			o.PHP.FPMAddress = "tcp://" + addr // another spelling of the same address
		}
		all = append(all, o)
	}

	h := New(logger.New("error", "text"))
	h.SetDomains(all)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/upload.php", strings.NewReader(""))
	ctx := router.AcquireContext(rec, req)
	defer router.ReleaseContext(ctx)
	ctx.DocumentRoot = domain.Root
	ctx.ResolvedPath = domain.Root + "/upload.php"
	h.ServeWith(ctx, &domain, domain.PHP.FPMAddress, domain.PHP.Env)

	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the FastCGI responder received no request")
	}
	mu.Lock()
	defer mu.Unlock()
	return params
}

// A php-fpm worker keeps a PHP_ADMIN_VALUE for every later request it serves,
// whatever site it is for, so one domain's max_upload became the limit of
// every other domain on the same address (checked with PHP 8.3 php-fpm).
// It is sent only where no domain asking for a different limit shares the
// address.
func TestMaxUploadOnlyWhereAddressNotShared(t *testing.T) {
	a := config.Domain{Host: "a.test", Root: "/srv/www/a", PHP: config.PHPConfig{MaxUpload: 64 * config.MB}}

	t.Run("sole domain on its address", func(t *testing.T) {
		got := paramsWithDomains(t, a, config.Domain{Host: "c.test", Root: "/srv/www/c", PHP: config.PHPConfig{FPMAddress: "unix:/run/php/other.sock"}})
		if !strings.Contains(got["PHP_ADMIN_VALUE"], "upload_max_filesize = 67108864") {
			t.Fatalf("max_upload not sent on an address of its own: %q", got["PHP_ADMIN_VALUE"])
		}
	})
	t.Run("shared with a domain that sets none", func(t *testing.T) {
		got := paramsWithDomains(t, a, config.Domain{Host: "b.test", Root: "/srv/www/b"})
		if strings.Contains(got["PHP_ADMIN_VALUE"], "upload_max_filesize") || strings.Contains(got["PHP_ADMIN_VALUE"], "post_max_size") {
			t.Fatalf("max_upload sent on an address b.test shares: %q", got["PHP_ADMIN_VALUE"])
		}
		if !strings.Contains(got["PHP_ADMIN_VALUE"], "open_basedir = ") {
			t.Fatalf("open_basedir lost: %q", got["PHP_ADMIN_VALUE"])
		}
	})
	t.Run("shared with a domain asking the same limit", func(t *testing.T) {
		got := paramsWithDomains(t, a, config.Domain{Host: "b.test", Root: "/srv/www/b", PHP: config.PHPConfig{MaxUpload: 64 * config.MB}})
		if !strings.Contains(got["PHP_ADMIN_VALUE"], "upload_max_filesize = 67108864") {
			t.Fatalf("an identical limit should still be sent: %q", got["PHP_ADMIN_VALUE"])
		}
	})
	t.Run("non-php domain on the address does not count", func(t *testing.T) {
		h := New(logger.New("error", "text"))
		h.SetDomains([]config.Domain{
			{Host: "a.test", Type: "php", PHP: config.PHPConfig{FPMAddress: "tcp:127.0.0.1:9", MaxUpload: 64 * config.MB}},
			{Host: "s.test", Type: "static", PHP: config.PHPConfig{FPMAddress: "tcp:127.0.0.1:9"}},
		})
		d := &config.Domain{Host: "a.test", PHP: config.PHPConfig{MaxUpload: 64 * config.MB}}
		if got := h.uploadLimitFor(d, "tcp:127.0.0.1:9"); got != 64*config.MB {
			t.Fatalf("uploadLimitFor = %d", got)
		}
	})
}

func TestUploadLimitForUnknownAddress(t *testing.T) {
	h := New(logger.New("error", "text"))
	d := &config.Domain{Host: "a.test", PHP: config.PHPConfig{MaxUpload: 64 * config.MB}}
	if got := h.uploadLimitFor(d, "127.0.0.1:9000"); got != 64*config.MB {
		t.Fatalf("before SetDomains: %d, want the domain's own limit", got)
	}
	h.SetDomains(nil)
	if got := h.uploadLimitFor(d, "127.0.0.1:9000"); got != 0 {
		t.Fatalf("address no configured domain uses: %d, want 0", got)
	}
}

func TestNormalizeFPMAddr(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "php8.3-fpm.sock")
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "php-fpm.sock")
	if err := os.Symlink(sock, link); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(sock)
	for _, in := range []string{"unix:" + sock, sock, "unix:" + link, link, "unix://" + sock, "unix:" + dir + "/./php8.3-fpm.sock"} {
		if got := normalizeFPMAddr(in); got != "unix:"+resolved {
			t.Errorf("normalizeFPMAddr(%q) = %q, want %q", in, got, "unix:"+resolved)
		}
	}
	for _, in := range []string{"tcp:php:9000", "tcp://php:9000", "php:9000", " tcp:PHP:9000 "} {
		if got := normalizeFPMAddr(in); got != "tcp:php:9000" {
			t.Errorf("normalizeFPMAddr(%q) = %q, want tcp:php:9000", in, got)
		}
	}
}
