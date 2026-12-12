package server

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F72704: FragmentAllowed must return false (not panic) on malformed ESI src.
func TestFragmentAllowedMalformedSrcDoesNotPanic(t *testing.T) {
	cfg := &config.Config{
		Global: config.GlobalConfig{
			WorkerCount: "1", LogLevel: "error", LogFormat: "text",
			HTTPListen: ":18396", HTTPSListen: ":18397",
		},
		Domains: []config.Domain{
			{Host: "example.com", Type: "static", Root: t.TempDir(), SSL: config.SSLConfig{Mode: "off"}},
		},
	}
	s := New(cfg, logger.New("error", "text"))
	parent := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)

	for _, bad := range []string{"/frag\nbar", "/frag%ZZ"} {
		if s.FragmentAllowed("example.com", bad, parent) {
			t.Errorf("FragmentAllowed(%q) = true, want false", bad)
		}
	}
	if !s.FragmentAllowed("example.com", "/frag.html", parent) {
		t.Error("FragmentAllowed(/frag.html) = false, want true")
	}
}

// F72706: startHTTPS must not leave s.httpsSrv non-nil when net.Listen fails,
// and concurrent calls must be race-free under -race.
func TestStartHTTPSBindFailureLeavesNilAndConcurrentStartIsRaceFree(t *testing.T) {
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpsAddr := blocker.Addr().String()

	cfg := &config.Config{
		Global: config.GlobalConfig{
			WorkerCount: "1", LogLevel: "error", LogFormat: "text",
			HTTPListen: "127.0.0.1:0", HTTPSListen: httpsAddr,
		},
	}
	s := New(cfg, logger.New("error", "text"))
	t.Cleanup(func() { s.shutdown() })

	if err := s.startHTTPS(); err == nil {
		blocker.Close()
		t.Fatal("expected bind error while port is occupied")
	}
	if s.hasHTTPS() {
		blocker.Close()
		t.Fatal("s.httpsSrv remained non-nil after bind failure")
	}

	blocker.Close()

	gate := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			errs <- s.startHTTPS()
		}()
	}
	close(gate)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Errorf("concurrent startHTTPS returned error: %v", err)
		}
	}
	if !s.hasHTTPS() {
		t.Fatal("s.httpsSrv is nil after successful startHTTPS")
	}
}
