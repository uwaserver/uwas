package admin

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/metrics"
)

// tunnelBoot returns a function that boots an admin server on one state
// directory with a fake cloudflared, as a UWAS restart does.
func tunnelBoot(t *testing.T) func() *Server {
	t.Helper()
	t.Cleanup(cfDelClearState)
	dir, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cloudflared"), []byte("#!/bin/sh\nexec /bin/sleep 1000\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return func() *Server {
		cfDelClearState()
		s := New(&config.Config{Global: config.GlobalConfig{Admin: config.AdminConfig{Listen: "127.0.0.1:0", APIKey: "k"}}}, logger.New("error", "text"), metrics.New())
		s.SetConfigPath(filepath.Join(dir, "uwas.yaml"))
		t.Cleanup(func() { _ = s.cfRunner.StopAll() })
		return s
	}
}

func tunnelCall(t *testing.T, s *Server, method, path, body string, want int) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, withAdminContext(httptest.NewRequest(method, "/api/v1/cloudflare/tunnels"+path, strings.NewReader(body))))
	if rec.Code != want {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, rec.Code, want, rec.Body)
	}
	return rec.Body.String()
}

func waitTunnel(s *Server, id string, want bool) bool {
	for i := 0; i < 100 && s.cfRunner.StatusOf(id).Running != want; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	return s.cfRunner.StatusOf(id).Running == want
}

// F73166: tunnels stayed down after a UWAS restart. They come back by default;
// not when auto-start is off, nor when they were stopped by hand.
func TestTunnelsStartWithUWAS(t *testing.T) {
	boot := tunnelBoot(t)
	s := boot()
	ids := []string{"old", "manual", "stopped", "again"}
	var tunnels []cloudflareTunnel
	for _, id := range ids { // as an older version saved them: no auto-start fields
		tunnels = append(tunnels, cloudflareTunnel{ID: id, Name: id, ConnectorToken: "t"})
	}
	cfDelSetState(append(tunnels, cloudflareTunnel{ID: "tokenless", Name: "tokenless"})...)
	cloudflareMu.Lock()
	err := s.saveCloudflareStateLocked()
	cloudflareMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := tunnelCall(t, s, "GET", "", "", 200); strings.Count(got, `"auto_start":true`) != 5 {
		t.Fatalf("auto-start is not on by default: %s", got)
	}
	for _, id := range ids {
		tunnelCall(t, s, "POST", "/"+id+"/start", "", 200)
	}
	tunnelCall(t, s, "PUT", "/manual", `{"auto_start":false}`, 200)
	tunnelCall(t, s, "POST", "/stopped/stop", "", 200)
	tunnelCall(t, s, "POST", "/again/stop", "", 200)
	tunnelCall(t, s, "POST", "/again/start", "", 200)
	tunnelCall(t, s, "PUT", "/missing", `{"auto_start":false}`, 404)
	tunnelCall(t, s, "PUT", "/manual", `{}`, 400)
	if !waitTunnel(s, "manual", true) || !waitTunnel(s, "stopped", false) {
		t.Fatal("control: the setting must not stop a running tunnel, Stop must")
	}
	s.Close()

	s = boot()
	go s.Start()
	for id, want := range map[string]bool{"old": true, "again": true} {
		if !waitTunnel(s, id, want) {
			t.Errorf("tunnel %q running = %v after a restart, want %v", id, !want, want)
		}
	}
	for _, id := range []string{"manual", "stopped", "tokenless"} {
		if s.cfRunner.StatusOf(id).Running {
			t.Errorf("tunnel %q was started with UWAS", id)
		}
	}
	if got := tunnelCall(t, s, "GET", "", "", 200); strings.Count(got, `"auto_start":false`) != 1 {
		t.Errorf("the setting was not kept over a restart: %s", got)
	}
}

// Without systemd a self-update re-executes UWAS. A connector left running
// would be a second, untracked one next to that of the new image, and Stop
// could not end it.
func TestSelfUpdateReexecStopsTunnels(t *testing.T) {
	s := tunnelBoot(t)()
	cfDelSetState(cloudflareTunnel{ID: "a", Name: "a", ConnectorToken: "t"}, cloudflareTunnel{ID: "idle", Name: "idle", ConnectorToken: "t"})
	tunnelCall(t, s, "POST", "/a/start", "", 200)
	undo := s.stopChildrenForExec()
	if !waitTunnel(s, "a", false) {
		t.Error("the connector survives the re-exec")
	}
	undo() // the exec failed
	if !waitTunnel(s, "a", true) || s.cfRunner.StatusOf("idle").Running {
		t.Error("after a failed exec only the tunnels that ran must run again")
	}
}
