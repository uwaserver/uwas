//go:build unix

package phpmanager

import (
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/rlimit"
)

// F72940: StopDomain removed the cgroup itself, after releasing domainMu and
// right after the kill. A start in that gap lost the cgroup it had just
// created and ran unlimited; and when the killed worker had not exited yet,
// rmdir failed and nobody tried again, so deleting the stopped domain left the
// cgroup behind. The fake reports a removal made without the lock.
func TestStopDomainRemovesCgroupUnderLockOnceWorkerExited(t *testing.T) {
	defer rlimitTestHooks()()
	m := New(testLogger())
	m.installations = []PHPInstall{{Version: "8.4.27", Binary: "/x/php-cgi", SAPI: "cgi-fcgi"}}
	m.execCommand = func(string, ...string) *exec.Cmd { return exec.Command("sleep", "60") }

	type removal struct{ unlocked, exited bool }
	removals := make(chan removal, 8)
	pid := 0 // written before StopDomain, read by the removal
	rlimitApply = func(d string, _ rlimit.Limits) (string, error) { return "/sys/fs/cgroup/uwas/" + d, nil }
	rlimitAssignPID = func(_ string, p int) error { pid = p; return nil }
	rlimitRemove = func(string) error {
		var r removal
		if r.unlocked = m.domainMu.TryLock(); r.unlocked {
			m.domainMu.Unlock()
		}
		r.exited = syscall.Kill(pid, 0) != nil
		removals <- r
		return nil
	}

	if _, err := m.AssignDomain("a.test", "8.4"); err != nil {
		t.Fatal(err)
	}
	m.SetDomainLimits("a.test", rlimit.Limits{MemoryMB: 64})
	for round := range 2 { // the second round starts the stopped domain again
		if err := m.StartDomain("a.test"); err != nil {
			t.Fatal(err)
		}
		if err := m.StopDomain("a.test"); err != nil {
			t.Fatal(err)
		}
		select {
		case r := <-removals:
			if r.unlocked {
				t.Fatalf("round %d: cgroup removed without domainMu: a concurrent start loses its cgroup", round)
			}
			if !r.exited {
				t.Fatalf("round %d: cgroup removal tried before the worker exited", round)
			}
		case <-time.After(10 * time.Second): // failure guard only
			t.Fatalf("round %d: cgroup of the stopped domain was never removed", round)
		}
	}
	m.UnassignDomain("a.test")
}
