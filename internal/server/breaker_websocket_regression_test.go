package server

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	proxyhandler "github.com/uwaserver/uwas/internal/handler/proxy"
)

func breakerDomain(addr string, threshold int, timeout time.Duration, dir string) config.Domain {
	return config.Domain{Host: "b.test", Root: dir, Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
		Proxy: config.ProxyConfig{WebSocket: true, AllowPrivateUpstreams: true,
			Upstreams:      []config.Upstream{{Address: addr, Weight: 1}},
			CircuitBreaker: config.CircuitConfig{Threshold: threshold, Timeout: config.Duration{Duration: timeout}}}}
}

// openRequest sends a request over its own connection and returns once the
// response head is in, leaving the connection open.
func openRequest(t *testing.T, front *httptest.Server, path string, ws bool) int {
	t.Helper()
	c, err := net.Dial("tcp", front.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	up := ""
	if ws {
		up = "Upgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n"
	}
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: b.test\r\nUser-Agent: uwas-test\r\n%s\r\n", path, up)
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return resp.StatusCode
}

// F73191: after an outage one request is let through to test the backend. When
// that was a WebSocket or an event stream, its outcome was only recorded once
// the connection ended, and every other visitor got 503 for as long as it
// stayed open, although the backend had answered.
func TestHalfOpenBreakerClosesWhenAStreamIsAnswered(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fail":
			w.WriteHeader(500)
		case "/ws":
			c, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			defer c.Close()
			fmt.Fprint(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
			io.Copy(io.Discard, c)
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: 1\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	t.Cleanup(origin.Close)
	next := func(path string, ws bool) string {
		s := auditServer(t, breakerDomain(origin.URL, 1, time.Nanosecond, t.TempDir()), false)
		front := httptest.NewServer(http.HandlerFunc(s.handleRequest))
		t.Cleanup(front.Close)
		openRequest(t, front, "/fail", false)
		if st := s.proxyBreakers["b.test"].State(); st != proxyhandler.CircuitOpen {
			t.Fatalf("control: breaker state %v after a failure, want open", st)
		}
		first := openRequest(t, front, path, ws)
		return fmt.Sprintf("%d then %d", first, openRequest(t, front, "/", false))
	}
	if got := next("/", false); got != "200 then 200" {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	auditVerdict(t, "F73191", "ws 101 then 200, events 200 then 200", "ws "+next("/ws", true)+", events "+next("/events", false))
}

// F73192: a WebSocket handshake that failed because the backend was down was
// recorded as a 200: in the statistics, the log and the circuit breaker, whose
// failure count each reconnecting client reset.
func TestFailedWebSocketHandshakeCountsAsFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + ln.Addr().String()
	ln.Close()
	run := func(ws bool) string {
		s := auditServer(t, breakerDomain(dead, 2, time.Hour, t.TempDir()), false)
		front := httptest.NewServer(http.HandlerFunc(s.handleRequest))
		defer front.Close()
		out := fmt.Sprint(openRequest(t, front, "/x", ws), " ", openRequest(t, front, "/x", ws))
		front.Close() // both requests are recorded
		m := s.metrics.DomainStatsSnapshot()["b.test"]
		return fmt.Sprintf("%s 2xx=%d 5xx=%d next=%d", out, m["status_2xx"], m["status_5xx"], auditDo(s, "GET", "b.test", "/").Code)
	}
	const want = "502 502 2xx=0 5xx=2 next=503"
	if got := run(false); got != want {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	got := run(true)
	auditVerdict(t, "F73192", want, strings.TrimSpace(got))
}
