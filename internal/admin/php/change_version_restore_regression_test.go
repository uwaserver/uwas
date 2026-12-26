package php

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// siteDeps keeps php.version and the FPM address the way the admin server's
// config does. A request that stores holdVersion waits for gate.
type siteDeps struct {
	*fakeDeps
	mu            sync.Mutex
	version, addr string
	live          string // the address last applied to the running server
	holdVersion   string
	held, gate    chan struct{}
}

func (d *siteDeps) SetDomainPHPVersion(_, v string) (string, bool) {
	if d.holdVersion != "" && v == d.holdVersion {
		close(d.held)
		<-d.gate
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	old := d.version
	d.version = v
	return old, true
}
func (d *siteDeps) SetDomainPHPPool(_, _ string) (string, bool) { return "", true }
func (d *siteDeps) SetDomainFPMAddress(_, addr string) {
	d.mu.Lock()
	d.addr = addr
	d.mu.Unlock()
}
func (d *siteDeps) PersistConfig() error { return nil }
func (d *siteDeps) NotifyDomainChange() {
	d.mu.Lock()
	d.live = d.addr
	d.mu.Unlock()
}

// newVersionSite is a site on a running worker of its own on PHP 8.6.1, with
// 8.7.0 installed as well.
func newVersionSite(t *testing.T) (*Handler, *siteDeps, *phpmanager.Manager) {
	t.Helper()
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep binary")
	}
	worker := filepath.Join(t.TempDir(), "php-cgi")
	if err := os.WriteFile(worker, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := phpmanager.New(logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)
	mgr.SetInstallationsForTesting([]phpmanager.PHPInstall{
		{Version: "8.6.1", Binary: worker, SAPI: "cgi-fcgi"},
		{Version: "8.7.0", Binary: worker, SAPI: "cgi-fcgi"},
	})
	mgr.SetDomainPool("v.example", true) // never a php-fpm socket of this machine
	dp, err := mgr.AssignDomainWithRoot("v.example", "8.6.1", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.StartDomain("v.example"); err != nil {
		t.Fatal(err)
	}
	d := &siteDeps{fakeDeps: &fakeDeps{mgr: mgr, admin: true}, version: "8.6.1", addr: dp.ListenAddr, live: dp.ListenAddr,
		held: make(chan struct{}), gate: make(chan struct{})}
	return New(d), d, mgr
}

func changeVersion(h *Handler, version string) int {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/php/domains/v.example/version", strings.NewReader(`{"version":"`+version+`"}`))
	req.SetPathValue("domain", "v.example")
	h.DomainChangeVersion(rec, req)
	return rec.Code
}

func checkSite(t *testing.T, d *siteDeps, mgr *phpmanager.Manager, wantVersion string) {
	t.Helper()
	d.mu.Lock()
	version, addr, live := d.version, d.addr, d.live
	d.mu.Unlock()
	running := mgr.RunningAddrForDomain("v.example")
	got := ""
	for _, dp := range mgr.GetDomainInstances() {
		got = dp.Version
	}
	t.Logf("EXPECTED: config, live server and worker agree on the address, version %q\nACTUAL: config=%s live=%s worker=%s, config version=%s worker version=%s",
		wantVersion, addr, live, running, version, got)
	if running == "" || addr != running || live != running || version != got || (wantVersion != "" && got != wantVersion) {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F72971: a version change that is refused puts the site back on its old
// version, but on a new port, while the config was given the old one: every PHP
// request of the site failed until the next restart.
func TestFailedVersionChangeKeepsSiteServed(t *testing.T) {
	h, d, mgr := newVersionSite(t)
	if code := changeVersion(h, "8.7.0"); code != http.StatusOK {
		t.Fatalf("control: change to an installed version = %d", code)
	}
	if running := mgr.RunningAddrForDomain("v.example"); running == "" || running != d.addr {
		t.Fatalf("control: worker %q, config %q", running, d.addr)
	}
	t.Log("CONTROL OK")
	if code := changeVersion(h, "9.9"); code != http.StatusConflict {
		t.Fatalf("change to a version that is not installed = %d, want 409", code)
	}
	checkSite(t, d, mgr, "8.7.0")
}

// F72971, the pool change: it is rolled back because the config cannot be saved.
func TestFailedPoolChangeKeepsSiteServed(t *testing.T) {
	h, d, mgr := newVersionSite(t)
	t.Log("CONTROL OK")
	h.deps = &failPersistOnce{siteDeps: d}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/php/domains/v.example/pool", strings.NewReader(`{"pool":"dedicated"}`))
	req.SetPathValue("domain", "v.example")
	h.DomainChangePool(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("pool change = %d, want 500", rec.Code)
	}
	checkSite(t, d, mgr, "8.6.1")
}

type failPersistOnce struct {
	*siteDeps
	done bool
}

func (d *failPersistOnce) PersistConfig() error {
	if !d.done {
		d.done = true
		return os.ErrPermission
	}
	return nil
}

// F72972: a second version change ran while the first was between moving the
// worker and storing the result, so the config ended on the first one's version
// and address while the second one's worker served nothing.
func TestOverlappingVersionChangesAgree(t *testing.T) {
	h, d, mgr := newVersionSite(t)
	if code := changeVersion(h, "8.6.1"); code != http.StatusOK {
		t.Fatalf("control: single change = %d", code)
	}
	t.Log("CONTROL OK")
	d.holdVersion = "8.7.0"
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); changeVersion(h, "8.7.0") }()
	<-d.held
	second := make(chan struct{})
	go func() { defer wg.Done(); defer close(second); changeVersion(h, "8.6.1") }()
	// Bounds only how long the second request may run ahead of the held one;
	// the end state must agree in either order.
	select {
	case <-second:
	case <-time.After(time.Second):
	}
	close(d.gate)
	wg.Wait()
	checkSite(t, d, mgr, "")
}

// Edge cases of F72971: a refused change neither starts a site that was
// stopped nor moves one that runs on a PHP address of the operator's.
func TestFailedVersionChangeKeepsStoppedAndExternalSites(t *testing.T) {
	t.Run("stopped", func(t *testing.T) {
		h, d, mgr := newVersionSite(t)
		before := d.addr
		if err := mgr.StopDomain("v.example"); err != nil {
			t.Fatal(err)
		}
		if code := changeVersion(h, "9.9"); code != http.StatusConflict {
			t.Fatalf("code = %d", code)
		}
		if run := mgr.RunningAddrForDomain("v.example"); run != "" || d.addr != before {
			t.Fatalf("worker %q, config %q, want none and %q", run, d.addr, before)
		}
	})
	t.Run("external", func(t *testing.T) {
		h, d, mgr := newVersionSite(t)
		mgr.UnassignDomain("v.example")
		const ext = "192.0.2.7:9000"
		mgr.RegisterExistingDomain("v.example", "8.6.1", ext, "", map[string]string{"memory_limit": "64M"})
		d.addr = ext
		if code := changeVersion(h, "9.9"); code != http.StatusConflict {
			t.Fatalf("code = %d", code)
		}
		if d.addr != ext || mgr.GetDomainInstances()[0].ListenAddr != ext {
			t.Fatalf("config %q, assignment %q, want %q", d.addr, mgr.GetDomainInstances()[0].ListenAddr, ext)
		}
		if v := mgr.GetDomainConfig("v.example")["memory_limit"]; v != "64M" {
			t.Fatalf("memory_limit = %q", v)
		}
	})
}
