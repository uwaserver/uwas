package cloudflare

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// tailTestGoroutineWith reports whether some goroutine's stack contains every frame.
func tailTestGoroutineWith(frames ...string) bool {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	for _, g := range strings.Split(string(buf[:n]), "\n\n") {
		ok := true
		for _, f := range frames {
			ok = ok && strings.Contains(g, f)
		}
		if ok {
			return true
		}
	}
	return false
}

func tailTestWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
	}
}

func tailTestOpenFIFO(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}

// The log tail must keep what cloudflared wrote right before it exited — its
// final error line is the reason it stopped. monitor() called cmd.Wait while
// the output drain was still reading; Wait closes the pipe, so anything not
// read yet was dropped (F69700).
//
// Gated, no sleeps: the fake connector writes once it is released through a
// FIFO, then waits on a second FIFO before exiting. The test holds the ring
// buffer's lock so the drain parks after its first 4096-byte read, lets the
// connector exit, and releases the lock only once the monitor has reaped it
// (or is waiting for the drains to finish).
func TestTunnelTailKeepsFinalOutputOfExitedConnector(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses FIFOs and /bin/sh")
	}
	for _, prefix := range []int{10, 5000} {
		t.Run(fmt.Sprintf("prefix_%d", prefix), func(t *testing.T) {
			dir := t.TempDir()
			gate1, gate2 := filepath.Join(dir, "g1.fifo"), filepath.Join(dir, "g2.fifo")
			for _, g := range []string{gate1, gate2} {
				if err := syscall.Mkfifo(g, 0o600); err != nil {
					t.Skipf("mkfifo: %v", err)
				}
			}
			script := fmt.Sprintf(`cat %q >/dev/null; printf '%%s\nFATAL: tunnel token rejected\n' "$(head -c %d /dev/zero | tr '\0' x)"; cat %q >/dev/null; exit 1`, gate1, prefix, gate2)
			orig := execCommandFn
			defer func() { execCommandFn = orig }()
			execCommandFn = func(string, ...string) *exec.Cmd { return exec.Command("/bin/sh", "-c", script) }

			r := NewRunner(nil)
			r.binary = "/fake/cloudflared"
			if err := r.Start("t1", "tok"); err != nil {
				t.Fatalf("Start: %v", err)
			}
			defer r.Stop("t1")
			r.mu.Lock()
			ring := r.procs["t1"].logTail
			r.mu.Unlock()

			ring.mu.Lock()
			tailTestOpenFIFO(t, gate1)
			tailTestWaitFor(t, "drain parked on the ring lock", func() bool {
				return tailTestGoroutineWith("cloudflare.drainOutput", "(*ringBuffer).Write", "sync.(*Mutex).Lock")
			})
			tailTestOpenFIFO(t, gate2)
			tailTestWaitFor(t, "monitor reaped the connector or waits for the drains", func() bool {
				return !r.IsRunning("t1") || tailTestGoroutineWith("cloudflare.(*Runner).monitor", "sync.(*WaitGroup).Wait")
			})
			ring.mu.Unlock()
			tailTestWaitFor(t, "connector reaped", func() bool { return !r.IsRunning("t1") })
			tailTestWaitFor(t, "output drains finished", func() bool { return !tailTestGoroutineWith("cloudflare.drainOutput") })

			tail := r.Tail("t1")
			if !strings.HasSuffix(tail, "FATAL: tunnel token rejected") || strings.Count(tail, "x") != prefix {
				t.Fatalf("log tail lost the connector's last output: final line present=%v, %d/%d prefix bytes",
					strings.Contains(tail, "FATAL"), strings.Count(tail, "x"), prefix)
			}
		})
	}
}
