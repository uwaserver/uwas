//go:build unix

package phpmanager

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// F70200: StartDomain publishes the worker's address through the
// domain-change callback after releasing domainMu. A start whose publish is
// delayed (the server's callback waits for configMu) lands after a later
// restart has moved the domain to another port, so the stale address wins in
// the config the request path routes by.
func stalePublishRun(t *testing.T, delayFirst bool) (published []string, running string) {
	const domain = "tenant.test"
	addrA := "127.0.0.1:19511"

	var heldMu sync.Mutex
	held := map[string]bool{}
	oldFree := domainPortFreeFn
	domainPortFreeFn = func(a string) bool { heldMu.Lock(); defer heldMu.Unlock(); return !held[a] }
	t.Cleanup(func() { domainPortFreeFn = oldFree })

	m := New(testLogger())
	m.installations = []PHPInstall{{Version: "8.4.19", Binary: filepath.Join(t.TempDir(), "php-cgi"), SAPI: "cgi-fcgi"}}
	m.execCommand = func(string, ...string) *exec.Cmd { return exec.Command("sleep", "100") }
	m.nextPort = 19610

	var pubMu sync.Mutex
	entered := make(chan struct{})
	release := make(chan struct{})
	calls := 0
	m.SetDomainChangeFunc(func(_, addr string) {
		pubMu.Lock()
		calls++
		n := calls
		pubMu.Unlock()
		if delayFirst && n == 1 {
			close(entered)
			<-release // the server's callback waiting for configMu
		}
		pubMu.Lock()
		published = append(published, addr)
		pubMu.Unlock()
	})
	m.RegisterExistingDomain(domain, "8.4", addrA, t.TempDir(), nil)

	first := make(chan error, 1)
	go func() { first <- m.StartDomain(domain) }()
	if delayFirst {
		<-entered
	} else if err := <-first; err != nil {
		t.Fatal(err)
	}

	// Another process takes A; the restart moves the domain to a free port.
	heldMu.Lock()
	held[addrA] = true
	heldMu.Unlock()
	if err := m.StopDomain(domain); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() { second <- m.StartDomain(domain) }()
	// Wait until the second start has installed its worker (proc set under
	// domainMu, before its publish).
	for {
		if a := m.RunningAddrForDomain(domain); a != "" && a != addrA {
			break
		}
		runtime.Gosched()
	}
	if delayFirst {
		close(release)
		if err := <-first; err != nil {
			t.Fatal(err)
		}
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.StopDomain(domain) })
	pubMu.Lock()
	defer pubMu.Unlock()
	return append([]string(nil), published...), m.RunningAddrForDomain(domain)
}

func TestStartDomainDelayedPublishDoesNotLeaveStaleAddress(t *testing.T) {
	ctrlPub, ctrlRun := stalePublishRun(t, false)
	t.Logf("CONTROL (no delay): published=%v running=%s", ctrlPub, ctrlRun)
	if len(ctrlPub) == 0 || ctrlPub[len(ctrlPub)-1] != ctrlRun {
		t.Fatalf("control published %v, running %s", ctrlPub, ctrlRun)
	}

	pub, run := stalePublishRun(t, true)
	last := ""
	if len(pub) > 0 {
		last = pub[len(pub)-1]
	}
	t.Logf("EXPECTED: last published address == running worker address %s", run)
	t.Logf("ACTUAL:   published sequence %v, config ends at %s", pub, last)
	if last != run {
		t.Fatalf("config routes the domain to %s (now held by another process) while its worker listens on %s", last, run)
	}
}
