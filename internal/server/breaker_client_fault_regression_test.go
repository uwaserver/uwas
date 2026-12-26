package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	proxyhandler "github.com/uwaserver/uwas/internal/handler/proxy"
)

type brokenUpload struct{}

func (brokenUpload) Read([]byte) (int, error) { return 0, errors.New("client went away") }
func (brokenUpload) Close() error             { return nil }

// F72937: what a client does to its own request says nothing about the backend.
// Visitors who closed a slow page were counted as backend failures and opened
// the circuit breaker for everyone, and a broken upload, answered 400 without
// the backend finishing it, counted as a success and closed a half-open one.
func TestCircuitBreakerIgnoresClientFaults(t *testing.T) {
	arrived := make(chan struct{}, 16)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow":
			arrived <- struct{}{}
			<-r.Context().Done()
		case "/refuse":
			w.WriteHeader(http.StatusBadRequest)
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			io.WriteString(w, "ok")
		}
	}))
	defer origin.Close()
	server := func(timeout time.Duration) *Server {
		return auditServer(t, config.Domain{Host: "b.test", Root: t.TempDir(), Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
			Proxy: config.ProxyConfig{AllowPrivateUpstreams: true, Upstreams: []config.Upstream{{Address: origin.URL, Weight: 1}},
				CircuitBreaker: config.CircuitConfig{Threshold: 3, Timeout: config.Duration{Duration: timeout}}}}, false)
	}
	do := func(s *Server, ctx context.Context, path string, body io.ReadCloser) int {
		r := httptest.NewRequest("GET", path, nil).WithContext(ctx)
		if body != nil {
			r.Method, r.Body, r.ContentLength = "POST", body, 10
		}
		r.Host = "b.test"
		r.RemoteAddr = "203.0.113.9:4000"
		rec := httptest.NewRecorder()
		s.handleRequest(rec, r)
		return rec.Code
	}
	bg := context.Background()

	// Control: failures of the backend and server-side deadlines open it.
	for name, fault := range map[string]func(*Server){
		"500": func(s *Server) { do(s, bg, "/fail", nil) },
		"deadline": func(s *Server) {
			ctx, cancel := context.WithTimeout(bg, 20*time.Millisecond)
			defer cancel()
			do(s, ctx, "/slow", nil)
		},
	} {
		s := server(time.Hour)
		for i := 0; i < 3; i++ {
			fault(s)
		}
		if got := do(s, bg, "/", nil); got != http.StatusServiceUnavailable {
			t.Fatalf("control: after 3 x %s the next visitor got %d, want 503", name, got)
		}
	}
	for len(arrived) > 0 {
		<-arrived
	}

	// halfOpen returns a server whose next request is the recovery probe.
	halfOpen := func() *Server {
		s := server(time.Nanosecond)
		for i := 0; i < 3; i++ {
			do(s, bg, "/fail", nil)
		}
		return s
	}
	state := func(s *Server) proxyhandler.CircuitState { return s.proxyBreakers["b.test"].State() }
	// Control: a refusal by the backend itself is an answer and closes it.
	if s := halfOpen(); do(s, bg, "/refuse", nil) != http.StatusBadRequest || state(s) != proxyhandler.CircuitClosed {
		t.Fatal("control: a 400 sent by the backend must close a half-open breaker")
	}
	t.Log("CONTROL OK")

	s := server(time.Hour)
	for i := 0; i < 3; i++ {
		ctx, cancel := context.WithCancel(bg)
		done := make(chan struct{})
		go func() { do(s, ctx, "/slow", nil); close(done) }()
		<-arrived // the backend holds the request; only now does the client leave
		cancel()
		<-done
	}
	next := do(s, bg, "/", nil)

	h := halfOpen()
	upload := do(h, bg, "/", brokenUpload{})
	afterUpload := state(h)
	probe := do(h, bg, "/", nil) // the probe slot is free again
	auditVerdict(t, "F72937", "after cancels=200 upload=400 closed=false probe=200 closed=true",
		fmt.Sprintf("after cancels=%d upload=%d closed=%v probe=%d closed=%v", next, upload,
			afterUpload == proxyhandler.CircuitClosed, probe, state(h) == proxyhandler.CircuitClosed))
}
