//go:build linux

package proxy

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// blackholeAddr returns an address whose accept queue is full, so further
// connects time out as they do for a powered-off host.
func blackholeAddr(t *testing.T) string {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", sa.(*syscall.SockaddrInet4).Port)
	for i := 0; i < 16; i++ {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err != nil {
			return addr
		}
		t.Cleanup(func() { c.Close() })
	}
	t.Skip("cannot saturate a listen queue on this system")
	return ""
}

// F72880: a backend that does not answer the connect (host down) ended the
// request with 504 although it was never sent and another backend was healthy.
func TestDialTimeoutFailsOverToNextBackend(t *testing.T) {
	var got string
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + string(b)
	}))
	defer good.Close()
	serve := func(method, body string, read time.Duration, addrs ...string) int {
		d := newTestDomain()
		d.Proxy.Timeouts.Connect = config.Duration{Duration: 150 * time.Millisecond}
		d.Proxy.Timeouts.Read = config.Duration{Duration: read}
		var ups []UpstreamConfig
		for _, a := range addrs {
			ups = append(ups, UpstreamConfig{Address: a})
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/", strings.NewReader(body))
		New(newTestLogger()).Serve(newTestContext(rec, req), d, NewUpstreamPool(ups), firstBackend{})
		return rec.Code
	}
	dead := blackholeAddr(t)
	for _, m := range []string{"GET", "POST"} {
		got = ""
		if code := serve(m, "x=1", 5*time.Second, dead, good.URL); code != 200 || got != m+" x=1" {
			t.Errorf("%s: status %d, second backend got %q; want 200 and the request", m, code, got)
		}
	}
	// No other backend: still a gateway timeout.
	if code := serve("GET", "", 5*time.Second, dead); code != http.StatusGatewayTimeout {
		t.Errorf("only backend times out: status %d, want 504", code)
	}
	// A backend that took the request and stays silent may have acted on it.
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer slow.Close()
	defer close(release)
	got = ""
	if code := serve("POST", "x=1", 200*time.Millisecond, slow.URL, good.URL); code != http.StatusGatewayTimeout || got != "" {
		t.Errorf("silent backend: status %d, second backend got %q; want 504 and nothing", code, got)
	}
}
