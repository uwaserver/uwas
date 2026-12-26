//go:build unix

package phpmanager

import (
	"net"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

func restartRetryManager(run func(call int32) *exec.Cmd) (*Manager, *atomic.Int32) {
	m := New(testLogger())
	m.installations = []PHPInstall{{Version: "8.3.0", Binary: "/usr/bin/php-cgi8.3", SAPI: "cgi-fcgi"}}
	calls := new(atomic.Int32)
	m.execCommand = func(string, ...string) *exec.Cmd { return run(calls.Add(1)) }
	return m, calls
}

// F72991: an automatic restart that could not start the worker (a fork failure,
// the binary being replaced by a package upgrade) ended supervision, and the
// site had no PHP until somebody started it by hand.
func TestFailedAutoRestartIsRetried(t *testing.T) {
	recovered := make(chan struct{})
	m, calls := restartRetryManager(func(call int32) *exec.Cmd {
		switch call {
		case 1:
			return exec.Command("sh", "-c", "exit 1") // the crash
		case 2:
			return exec.Command("/nonexistent/php-cgi") // the restart that fails
		default:
			if call == 3 {
				close(recovered)
			}
			return exec.Command("sleep", "60")
		}
	})
	t.Cleanup(m.StopAll)
	if _, err := m.AssignDomain("retry.test", "8.3"); err != nil {
		t.Fatal(err)
	}
	if err := m.StartDomain("retry.test"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-recovered:
	case <-time.After(6 * time.Second):
		t.Fatalf("EXPECTED: a third start attempt  ACTUAL: %d attempts, the site stays without PHP", calls.Load())
	}
}

// A stop issued while a failed restart waits for its next attempt cancels it.
func TestStopCancelsRestartRetry(t *testing.T) {
	failed := make(chan struct{})
	m, calls := restartRetryManager(func(call int32) *exec.Cmd {
		if call == 1 {
			return exec.Command("sh", "-c", "exit 1")
		}
		if call == 2 {
			close(failed)
		}
		return exec.Command("/nonexistent/php-cgi")
	})
	if _, err := m.AssignDomain("cancel.test", "8.3"); err != nil {
		t.Fatal(err)
	}
	if err := m.StartDomain("cancel.test"); err != nil {
		t.Fatal(err)
	}
	<-failed
	_ = m.StopDomain("cancel.test") // waits for domainMu, so after the failed start
	time.Sleep(1500 * time.Millisecond)
	if n := calls.Load(); n != 2 {
		t.Fatalf("EXPECTED: no start after the stop  ACTUAL: %d starts", n)
	}
}

// F72995: starting the PHP of a domain registered on an external TCP address
// gives it a worker of its own on another port. Unless it is reported as such,
// the next reload moves the domain back to the external address
// (server.keepAssignedPHPAddrs) and the panel says its settings do not apply.
func TestStartedWorkerOfRegisteredDomainIsItsOwn(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0") // the external pool
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	portFree := domainPortFreeFn
	domainPortFreeFn = loopbackPortFree
	t.Cleanup(func() { domainPortFreeFn = portFree })
	m, _ := restartRetryManager(func(int32) *exec.Cmd { return exec.Command("sleep", "60") })
	t.Cleanup(m.StopAll)
	m.RegisterExistingDomain("ext.test", "8.3", ln.Addr().String(), "", nil)

	dedicated := func() (DomainPHP, bool) {
		for _, dp := range m.GetDomainInstances() {
			if dp.Domain == "ext.test" {
				return dp, dp.Dedicated
			}
		}
		t.Fatal("domain not listed")
		return DomainPHP{}, false
	}
	if _, own := dedicated(); own { // control: still on the external pool
		t.Fatal("CONTROL FAILED: an external address counts as the domain's own worker")
	}
	if err := m.StartDomain("ext.test"); err != nil {
		t.Fatal(err)
	}
	if dp, own := dedicated(); !own || dp.ListenAddr == ln.Addr().String() {
		t.Fatalf("EXPECTED: dedicated worker on another port  ACTUAL: dedicated=%v listen=%s pid=%d", own, dp.ListenAddr, dp.PID)
	}
}
