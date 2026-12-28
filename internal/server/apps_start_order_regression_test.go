package server

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73500: a reload builds the proxy pools before it starts the apps it finds
// new or stopped, so their domains answered 502 until the next reload.
func TestReloadRoutesToAppsItStarts(t *testing.T) {
	s, mgr := bootServerWithApp(t)
	dir := t.TempDir()
	s.configPath = filepath.Join(dir, "uwas.yaml")
	if err := os.WriteFile(s.configPath, []byte(`global:
  http_listen: "127.0.0.1:18392"
  log_level: error
domains:
  - host: app.test
    type: proxy
    ssl: {mode: "off"}
    proxy:
      upstreams: [{address: "apps://demo"}]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Store().Save(&apps.App{Name: "demo", Runtime: apps.RuntimeCustom, Command: "sleep 30", WorkDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	live := mgr.ListenAddrForPort("demo", 0)
	if live == "" {
		t.Fatal("control: the reload did not start the app")
	}
	if got := poolHost(t, s, "app.test"); got != live {
		t.Errorf("after the reload the domain goes to %s, the app listens on %s", got, live)
	}
}

// F73501: Start waited for every app before it opened a listener. A docker
// app whose daemon hangs, or whose image has to be built or pulled, kept
// every site down for as long as that took.
func TestSlowAppDoesNotHoldBackListeners(t *testing.T) {
	procs := runtime.GOMAXPROCS(0) // Start sets it from worker_count
	defer runtime.GOMAXPROCS(procs)
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\necho \"$1\" >> "+calls+"\n"+
		"case $1 in run) sleep 9; echo c0ffee;; inspect) exit 1;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	dir := t.TempDir()
	s := New(&config.Config{Global: config.GlobalConfig{
		WorkerCount: "1", LogLevel: "error", LogFormat: "text", HTTPListen: addr, WebRoot: dir,
		PIDFile: filepath.Join(dir, "pid"),
	}}, logger.New("error", "text"))
	mgr := apps.NewManager(apps.NewStore(filepath.Join(dir, "apps.d")), nil)
	s.appsMgr = mgr
	if err := mgr.Register(&apps.App{Name: "slow", Runtime: apps.RuntimeDocker, Docker: apps.DockerSpec{Image: "x/y:1", ContainerPort: 80}}); err != nil {
		t.Fatal(err)
	}
	old := appsStartWait
	appsStartWait = 200 * time.Millisecond
	defer func() { appsStartWait = old }()
	done := make(chan error, 1)
	go func() { done <- s.Start() }()
	defer func() {
		s.cancel()
		select {
		case <-done:
		case <-time.After(60 * time.Second):
			t.Error("Start did not return")
		}
		// The container the start in flight still created is not left behind.
		if b, _ := os.ReadFile(calls); !strings.Contains(string(b), "run\nstop\n") {
			t.Errorf("docker calls: %q, want a stop after the run", b)
		}
	}()
	deadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get("http://" + addr + "/healthz"); err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("no listener 7 s after Start: the server waits for the app")
}

// F73523: an app that was up went on answering 502 while another one was still
// starting, since the pools were rebuilt only after the slowest.
func TestReadyAppIsServedWhileAnotherStarts(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\n"+
		"case $1 in run) sleep 4; echo c0ffee;; inspect) exit 1;; esac\n"), 0o755); err != nil {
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
	done := s.startRegisteredApps()
	defer func() { <-done }()
	select {
	case <-done:
		t.Fatal("control: the slow app is already up")
	default:
	}
	live := mgr.ListenAddrForPort("demo", 0)
	if live == "" {
		t.Fatal("control: the fast app is not up")
	}
	s.routeMu.RLock() // the start still running swaps the pools later
	got := poolHost(t, s, "app.test")
	s.routeMu.RUnlock()
	if got != live {
		t.Errorf("the domain goes to %s, the app listens on %s", got, live)
	}
}
