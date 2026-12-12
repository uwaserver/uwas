package php

import (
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

// poolOverlapDeps keeps php.pool and the FPM address the way the admin
// server's config does, and holds the first pool change right after it has
// stored php.pool.
type poolOverlapDeps struct {
	*fakeDeps
	mu    sync.Mutex
	pool  string
	addr  string
	calls int
	held  chan struct{}
	gate  chan struct{}
}

func (d *poolOverlapDeps) SetDomainPHPPool(_, pool string) (string, bool) {
	d.mu.Lock()
	old := d.pool
	d.pool = pool
	d.calls++
	first := d.calls == 1
	d.mu.Unlock()
	if first {
		close(d.held)
		<-d.gate
	}
	return old, true
}
func (d *poolOverlapDeps) SetDomainFPMAddress(_, addr string) {
	d.mu.Lock()
	d.addr = addr
	d.mu.Unlock()
}
func (d *poolOverlapDeps) PersistConfig() error { return nil }
func (d *poolOverlapDeps) NotifyDomainChange()  {}

// F72100: a second pool change for a domain ran while the first was between
// storing php.pool and moving the worker. The first then started a dedicated
// worker after the second had stored "shared", so the config said shared (and
// the next start used the shared pool) while the domain ran a worker of its
// own and the PHP page showed it as dedicated.
func TestDomainChangePoolOverlappingRequestsAgree(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep binary")
	}
	worker := filepath.Join(t.TempDir(), "php-cgi")
	if err := os.WriteFile(worker, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := phpmanager.New(logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)
	mgr.SetInstallationsForTesting([]phpmanager.PHPInstall{{Version: "8.7.0", Binary: worker, SAPI: "cgi-fcgi"}})
	dp, err := mgr.AssignDomainWithRoot("race.example", "8.7.0", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.StartDomain("race.example"); err != nil {
		t.Fatal(err)
	}
	d := &poolOverlapDeps{fakeDeps: &fakeDeps{mgr: mgr, admin: true}, addr: dp.ListenAddr,
		held: make(chan struct{}), gate: make(chan struct{})}
	h := New(d)
	post := func(pool string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/php/domains/race.example/pool", strings.NewReader(`{"pool":"`+pool+`"}`))
		req.SetPathValue("domain", "race.example")
		h.DomainChangePool(rec, req)
		return rec.Code
	}

	var wg sync.WaitGroup
	codes := make([]int, 2)
	wg.Add(2)
	go func() { defer wg.Done(); codes[0] = post("dedicated") }()
	<-d.held
	second := make(chan struct{})
	go func() { defer wg.Done(); defer close(second); codes[1] = post("shared") }()
	// Give the second request the chance to run ahead of the held first one.
	// This wait only bounds how long that chance lasts; the check reads the
	// end state, which must agree whichever way the requests were ordered.
	select {
	case <-second:
	case <-time.After(time.Second):
	}
	close(d.gate)
	wg.Wait()

	d.mu.Lock()
	pool, addr := d.pool, d.addr
	d.mu.Unlock()
	dedicated := mgr.DomainPoolDedicated("race.example")
	running := mgr.RunningAddrForDomain("race.example")
	if (pool == "dedicated") != dedicated || addr != running {
		t.Fatalf("codes %v: config pool %q, manager dedicated %v, config address %s, running %s",
			codes, pool, dedicated, addr, running)
	}
	var inst phpmanager.DomainPHP
	for _, cur := range mgr.GetDomainInstances() {
		if cur.Domain == "race.example" {
			inst = cur
		}
	}
	if inst.DedicatedRequested != dedicated {
		t.Fatalf("instance %+v, manager dedicated %v", inst, dedicated)
	}
}
