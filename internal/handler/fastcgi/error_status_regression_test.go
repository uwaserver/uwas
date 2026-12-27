package fastcgi

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
)

func servePHPError(addr string, timeout time.Duration, req *http.Request) int {
	d := &config.Domain{Host: "php.test", Root: "/var/www", Type: "php",
		PHP: config.PHPConfig{FPMAddress: addr, IndexFiles: []string{"index.php"}, Timeout: config.Duration{Duration: timeout}}}
	rec := httptest.NewRecorder()
	ctx := router.AcquireContext(rec, req)
	defer router.ReleaseContext(ctx)
	ctx.DocumentRoot, ctx.ResolvedPath, ctx.OriginalURI = "/var/www", "/var/www/a.php", "/a.php"
	New(logger.New("error", "text")).ServeWith(ctx, d, addr, nil)
	return rec.Code
}

// F73193: a script still running when php.timeout (or a location's
// request_timeout) ran out was answered 502, as if PHP were down; a gateway
// that gives up waiting answers 504, as the proxy does.
func TestPHPTimeoutIsAGatewayTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0") // accepts, never answers
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	silent := "tcp:" + ln.Addr().String()
	gone, _ := net.Listen("tcp", "127.0.0.1:0")
	down := "tcp:" + gone.Addr().String()
	gone.Close()
	if got := servePHPError(down, 5*time.Second, httptest.NewRequest("GET", "/a.php", nil)); got != 502 {
		t.Fatalf("control: PHP down = %d, want 502", got)
	}
	t.Log("CONTROL OK")
	got := servePHPError(silent, 150*time.Millisecond, httptest.NewRequest("GET", "/a.php", nil))
	post := servePHPError(silent, 150*time.Millisecond, httptest.NewRequest("POST", "/a.php", strings.NewReader("x=1")))
	t.Logf("EXPECTED: 504 504\nACTUAL: %d %d", got, post)
	if got != 504 || post != 504 {
		t.Fatal("F73193: PROBLEM CONFIRMED")
	}
	t.Log("F73193: PROBLEM NOT REPRODUCED")
}

// F73194: a chunked upload cut off by LimitRequestBody was answered 400 where
// the same upload with a declared length gets 413.
func TestChunkedBodyOverRequestLimitIs413(t *testing.T) {
	send := func(body io.Reader) int {
		r := httptest.NewRequest("POST", "/a.php", body)
		r.ContentLength = -1
		r.Body = http.MaxBytesReader(nil, r.Body, 4)
		return servePHPError("tcp:127.0.0.1:1", time.Second, r)
	}
	if got := send(io.MultiReader(strings.NewReader("ab"), brokenReader{})); got != 400 {
		t.Fatalf("control: a broken upload = %d, want 400", got)
	}
	t.Log("CONTROL OK")
	got := send(strings.NewReader("abcdefgh"))
	t.Logf("EXPECTED: 413\nACTUAL: %d", got)
	if got != 413 {
		t.Fatal("F73194: PROBLEM CONFIRMED")
	}
	t.Log("F73194: PROBLEM NOT REPRODUCED")
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
