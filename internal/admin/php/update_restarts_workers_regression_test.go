//go:build unix

package php

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

type workerUpdateDeps struct {
	*lifecycleDeps
	run func() error
}

func (d *workerUpdateDeps) PhpRunUpdate(string) (string, error) { return "", d.run() }

// F73123: the package update replaces the binary on disk and restarts the
// distribution's php-fpm only. Workers UWAS started itself (dedicated pools,
// php-cgi) kept executing the old, vulnerable build while the panel already
// showed the new version without its advisory.
func TestUpdateRestartsWorkersUWASStarted(t *testing.T) {
	dir := t.TempDir()
	ini, ver := filepath.Join(dir, "php.ini"), filepath.Join(dir, "version")
	bin := filepath.Join(dir, "php-cgi")
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(ini, "")
	write(ver, "8.4.19")
	write(bin, `#!/bin/sh
case "$1" in
-v) echo "PHP $(cat `+ver+`) (cgi-fcgi)";;
-i) echo "Loaded Configuration File => `+ini+`";;
-m) echo "[PHP Modules]";;
*) exec sleep 60;;
esac
`)
	t.Cleanup(phpmanager.SetCandidatePathsForTesting(bin))
	mgr := phpmanager.New(logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)
	if err := mgr.Detect(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"site.test", "stopped.test"} {
		mgr.SetDomainPool(d, true)
		if _, err := mgr.AssignDomainWithRoot(d, "8.4", t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	if err := mgr.StartDomain("site.test"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.StartFPM("8.4", "127.0.0.1:19811"); err != nil {
		t.Fatal(err)
	}
	pids := func() (site, stopped, shared int) {
		for _, dp := range mgr.GetDomainInstances() {
			if dp.Domain == "site.test" {
				site = dp.PID
			} else {
				stopped = dp.PID
			}
		}
		for _, st := range mgr.Status() {
			shared = st.PID
		}
		return
	}
	site, _, shared := pids()
	d := &workerUpdateDeps{lifecycleDeps: &lifecycleDeps{fakeDeps: &fakeDeps{mgr: mgr, admin: true}}}

	d.run = func() error { return errors.New("apt failed") }
	post(New(d).Update, `{"version":"8.4"}`)
	if s, _, sh := pids(); site == 0 || shared == 0 || s != site || sh != shared {
		t.Fatalf("control: a failed update touched the workers: %d %d -> %d %d", site, shared, s, sh)
	}
	t.Log("CONTROL OK: a failed update leaves the workers alone")

	d.run = func() error { write(ver, "8.4.20"); return nil }
	if rec := post(New(d).Update, `{"version":"8.4"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	s, stopped, sh := pids()
	if s == site || s == 0 || sh == shared || sh == 0 {
		t.Fatalf("EXPECTED: new workers for the updated build\nACTUAL: domain worker %d -> %d, shared worker %d -> %d\nPROBLEM CONFIRMED", site, s, shared, sh)
	}
	if stopped != 0 {
		t.Errorf("a stopped domain was started (pid %d)", stopped)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
