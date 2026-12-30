package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73832: the bandwidth counters lived in memory only, so every restart and
// update started the month again and opened a site blocked at its limit.
func TestBandwidthLimitSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := func() *Server {
		cfg := &config.Config{Domains: []config.Domain{{
			Host: "limit.test", Type: "static", Root: dir, SSL: config.SSLConfig{Mode: "off"},
			Bandwidth: config.BandwidthConfig{Enabled: true, MonthlyLimit: 10, Action: "block"},
		}}}
		s := New(cfg, logger.New("error", "text"))
		s.SetConfigPath(filepath.Join(dir, "uwas.yaml"))
		return s
	}
	get := func(s *Server) int {
		rec := httptest.NewRecorder()
		s.handleRequest(rec, httptest.NewRequest("GET", "http://limit.test/index.html", nil))
		return rec.Code
	}
	stop := func(s *Server) { s.cancel(); s.shutdown() }

	s := start()
	if first, second := get(s), get(s); first != http.StatusOK || second != http.StatusServiceUnavailable {
		stop(s)
		t.Fatalf("control: got %d then %d, want 200 then 503", first, second)
	}
	stop(s)

	s = start()
	if code := get(s); code != http.StatusServiceUnavailable {
		t.Errorf("after a restart the site at its limit answers %d, want 503", code)
	}
	// A counter reset in the panel survives as well.
	s.bwMgr.Reset("limit.test")
	stop(s)

	s = start()
	defer stop(s)
	if code := get(s); code != http.StatusOK {
		t.Errorf("after a reset and a restart: %d, want 200", code)
	}
}
