package proxy

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

func refusedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// F72961: a request of unknown length was never failed over, not even when the
// first backend refused the connection and no byte had left. HTTP/3 reports
// every request without a Content-Length that way, plain GETs included.
func TestUnknownLengthRequestFailsOverOnDialError(t *testing.T) {
	var got atomic.Value
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.Store(r.Method + " " + string(b))
	}))
	defer good.Close()
	var sent atomic.Int64
	dies := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		panic(http.ErrAbortHandler)
	}))
	defer dies.Close()

	big := strings.Repeat("a", int(maxRetryBodyBytes)+1)
	for _, tc := range []struct {
		name, method, body, first string
		length                    int64
		want                      int
	}{
		{"control: sized GET", "GET", "", refusedAddr(t), 0, 200},
		{"GET", "GET", "", refusedAddr(t), -1, 200},
		{"chunked POST", "POST", "payload", refusedAddr(t), -1, 200},
		{"POST over the retry buffer", "POST", big, refusedAddr(t), int64(len(big)), 200},
		// The body went to the first backend: it cannot be sent twice.
		{"body already sent", "PUT", "payload", dies.URL, -1, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got.Store("")
			req := httptest.NewRequest(tc.method, "/", strings.NewReader(tc.body))
			req.ContentLength = tc.length
			rec := httptest.NewRecorder()
			pool := NewUpstreamPool([]UpstreamConfig{{Address: tc.first}, {Address: good.URL}})
			New(newTestLogger()).Serve(newTestContext(rec, req), newTestDomain(), pool, firstBackend{})
			want := tc.method + " " + tc.body
			if tc.want != 200 {
				want = ""
			}
			if rec.Code != tc.want || got.Load() != want {
				t.Errorf("EXPECTED: %d with %d request bytes at the healthy backend; ACTUAL: %d with %d", tc.want, len(want), rec.Code, len(got.Load().(string)))
			}
		})
	}
}

// F72960: the loader accepts ws:// and wss:// upstreams, but only the WebSocket
// tunnel understood the scheme: ordinary requests were answered 502, and health
// probes failed until the backend was taken out of rotation, tunnel included.
func TestWebSocketSchemeUpstreamServesHTTP(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "page") })
	plain, secure := httptest.NewServer(handler), httptest.NewTLSServer(handler)
	defer plain.Close()
	defer secure.Close()
	for _, addr := range []string{
		plain.URL, // control
		"ws" + strings.TrimPrefix(plain.URL, "http"),
		"WS" + strings.TrimPrefix(plain.URL, "http"),
		"wss" + strings.TrimPrefix(secure.URL, "https"),
	} {
		t.Run(addr, func(t *testing.T) {
			d := newTestDomain()
			d.Proxy.WebSocket, d.Proxy.InsecureSkipVerify = true, true
			d.Proxy.Upstreams = []config.Upstream{{Address: addr}}
			pool := NewUpstreamPool([]UpstreamConfig{{Address: addr}})
			hc := NewHealthChecker(pool, HealthConfig{Path: "/", Threshold: 1, InsecureSkipVerify: true}, newTestLogger())
			hc.checkAll()
			healthy := pool.All()[0].IsHealthy()
			pool.All()[0].SetState(StateHealthy)
			rec := httptest.NewRecorder()
			New(newTestLogger()).Serve(newTestContext(rec, httptest.NewRequest("GET", "/", nil)), d, pool, firstBackend{})
			if rec.Code != 200 || rec.Body.String() != "page" || !healthy {
				t.Errorf("EXPECTED: 200 \"page\", healthy; ACTUAL: %d %q, healthy=%v", rec.Code, rec.Body.String(), healthy)
			}
		})
	}
}

// A mirror backend goes through the same address validation (F72960).
func TestMirrorAcceptsWebSocketScheme(t *testing.T) {
	seen := make(chan string, 1)
	shadow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen <- r.URL.Path }))
	defer shadow.Close()
	m := NewMirror(MirrorConfig{Backend: "ws" + strings.TrimPrefix(shadow.URL, "http")}, newTestLogger())
	m.doMirror(httptest.NewRequest("GET", "/copied", nil), nil)
	select {
	case p := <-seen:
		if p != "/copied" {
			t.Errorf("mirrored path = %q", p)
		}
	default:
		t.Error("EXPECTED: the copy reaches the mirror backend; ACTUAL: nothing sent")
	}
}
