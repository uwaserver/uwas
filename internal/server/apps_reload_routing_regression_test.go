package server

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/config"
)

// F73572: the validator accepts "APPS://x", which was then dialled as written.
func TestAppsSchemeInAnyCase(t *testing.T) {
	s, mgr := bootServerWithApp(t)
	mgr.StartAll()
	want := "http://" + mgr.ListenAddrForPort("demo", 0)
	for _, addr := range []string{"apps://demo", "Apps://demo", " APPS://demo "} {
		if got := s.resolveAppsUpstream(addr); got != want {
			t.Errorf("%q resolves to %q, want %q", addr, got, want)
		}
	}
}

// F73574: the site follows an app that announces its port after a boot.
func TestAnnouncedPortReachesPool(t *testing.T) {
	s, mgr := bootServerWithApp(t)
	dir := t.TempDir()
	if err := mgr.Register(&apps.App{Name: "demo", Runtime: apps.RuntimeNode, WorkDir: filepath.Join(dir, "demo"),
		Command: "sh " + filepath.Join(dir, "app.sh")}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.sh"), []byte("sleep 1; echo 45310 > $UWAS_PORT_FILE; exec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if done := s.startRegisteredApps(); done != nil {
		<-done
	}
	got := ""
	for end := time.Now().Add(10 * time.Second); got != "127.0.0.1:45310" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.routeMu.RLock()
		got = poolHost(t, s, "app.test")
		s.routeMu.RUnlock()
	}
	if got != "127.0.0.1:45310" {
		t.Errorf("the domain goes to %s, the app announced 45310", got)
	}
}

// F73577: a reload waited for as long as the slowest app took to start.
func TestReloadDoesNotWaitForSlowApp(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\n"+
		"case $1 in run) sleep 5; echo c0ffee;; inspect) exit 1;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	s, mgr := bootServerWithApp(t)
	if err := mgr.Register(&apps.App{Name: "slow", Runtime: apps.RuntimeDocker, Docker: apps.DockerSpec{Image: "x/y:1", ContainerPort: 80}}); err != nil {
		t.Fatal(err)
	}
	old := appsStartWait
	appsStartWait = 1500 * time.Millisecond
	defer func() { appsStartWait = old }()
	begin := time.Now()
	s.startAppsAndResolve() // what a reload does last
	if d := time.Since(begin); d > 4*time.Second {
		t.Errorf("waited %s for the slow app", d)
	}
	live := mgr.ListenAddrForPort("demo", 0)
	s.routeMu.RLock()
	got := poolHost(t, s, "app.test")
	s.routeMu.RUnlock()
	if live == "" || got != live {
		t.Errorf("the domain goes to %s, the app listens on %q", got, live)
	}
	for end := time.Now().Add(15 * time.Second); s.appsStarting() && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *Server) appsStarting() bool {
	for _, i := range s.appsMgr.Instances() {
		if i.Name == "slow" && i.Starting {
			return true
		}
	}
	return false
}

// F73578: canary backends and the mirror accept apps://, but were given the
// address as written.
func TestCanaryAndMirrorReachApps(t *testing.T) {
	s, mgr := bootServerWithApp(t)
	mgr.StartAll()
	live := mgr.ListenAddrForPort("demo", 0)
	d := s.config.Domains[0]
	d.Proxy.Canary = config.CanaryConfig{Enabled: true, Weight: 10, Upstreams: []config.Upstream{{Address: "apps://demo"}}}
	hit := make(chan string, 1)
	ln, err := net.Listen("tcp", live)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { hit <- r.URL.Path })}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	d.Proxy.Mirror = config.MirrorConfig{Enabled: true, Percent: 100, Backend: "apps://demo"}
	s.rebuildProxyPools([]config.Domain{d})
	s.proxyMirrors["app.test"].Send(httptest.NewRequest("GET", "http://app.test/copied", nil), nil)
	select {
	case got := <-hit:
		if got != "/copied" {
			t.Errorf("mirrored path %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Error("the mirrored request did not reach the app")
	}
	if got := s.proxyCanaries["app.test"].CanaryPool().All()[0].URL.Host; got != live {
		t.Errorf("canary goes to %q, the app listens on %q", got, live)
	}
	if d.Proxy.Canary.Upstreams[0].Address != "apps://demo" {
		t.Errorf("the configuration was changed: %+v", d.Proxy.Canary.Upstreams)
	}
}
