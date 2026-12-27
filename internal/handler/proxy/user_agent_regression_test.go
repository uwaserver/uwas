package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/router"
)

// F73232: net/http's transport adds "Go-http-client/1.1" to a request whose
// User-Agent is missing, so the backend (and the shadow backend of a mirror) saw
// a client that does not exist.
func TestProxyAddsNoUserAgent(t *testing.T) {
	seen := make(chan string, 4)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, ok := r.Header["User-Agent"]
		if !ok {
			v = []string{"(none)"}
		}
		seen <- strings.Join(v, ",")
		io.WriteString(w, "ok")
	}))
	defer up.Close()
	pool := NewUpstreamPool([]UpstreamConfig{{Address: up.URL}})
	h := New(newTestLogger())
	send := func(ua string) string {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = "test.com"
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		h.Serve(router.AcquireContext(httptest.NewRecorder(), req), newTestDomain(), pool, firstBackend{})
		return <-seen
	}
	if got := send("curl/8"); got != "curl/8" {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK")
	bad := false
	if got := send(""); got != "(none)" {
		bad = true
		t.Errorf("proxy: EXPECTED: (none) ACTUAL: %s", got)
	}
	m := &Mirror{backend: up.URL, transport: &http.Transport{}, logger: newTestLogger(), allowPrivateUpstreams: true}
	m.doMirror(httptest.NewRequest("GET", "/", nil), nil)
	select {
	case got := <-seen:
		if got != "(none)" {
			bad = true
			t.Errorf("mirror: EXPECTED: (none) ACTUAL: %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("mirror sent nothing")
	}
	if bad {
		t.Log("PROBLEM CONFIRMED")
	} else {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}
