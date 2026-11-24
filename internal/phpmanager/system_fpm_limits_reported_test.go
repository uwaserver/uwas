package phpmanager

import (
	"bytes"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/rlimit"
)

type lockedLogBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedLogBuf) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedLogBuf) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// A domain served by the shared system php-fpm pool cannot be put in a
// per-domain cgroup. Its limits were recorded, echoed back and silently never
// applied, and a live change asked for a restart that applied nothing either.
// Like a cgroup failure on a php-cgi worker, it must be reported (F69900).
func TestSystemFPMDomainLimitsAreReportedNotEnforced(t *testing.T) {
	defer rlimitTestHooks()()
	origStat, origDial := osStat, netDialTimeout
	defer func() { osStat, netDialTimeout = origStat, origDial }()

	const sock = "/run/php/php8.4-fpm.sock"
	osStat = func(p string) (os.FileInfo, error) {
		if p == sock {
			return nil, nil
		}
		return nil, os.ErrNotExist
	}
	netDialTimeout = func(network, address string, _ time.Duration) (net.Conn, error) {
		if network == "unix" && address == sock {
			c1, c2 := net.Pipe()
			c2.Close()
			return c1, nil
		}
		return nil, fmt.Errorf("refused")
	}
	rlimitApply = func(string, rlimit.Limits) (string, error) {
		t.Error("a cgroup was built for the shared system pool")
		return "", nil
	}

	var buf lockedLogBuf
	m := New(&logger.Logger{Logger: slog.New(slog.NewTextHandler(&buf, nil))})
	m.installations = []PHPInstall{{Version: "8.4.19", Binary: "/usr/sbin/php-fpm8.4", SAPI: "fpm-fcgi"}}
	dp, err := m.AssignDomain("shared.test", "8.4")
	if err != nil {
		t.Fatalf("AssignDomain: %v", err)
	}
	if dp.ListenAddr != "unix:"+sock {
		t.Fatalf("domain not on the system socket: %q", dp.ListenAddr)
	}

	errorLines := func() int {
		n := 0
		for _, l := range strings.Split(buf.String(), "\n") {
			if strings.Contains(l, "level=ERROR") && strings.Contains(l, "shared.test") && strings.Contains(l, "limits") {
				n++
			}
		}
		return n
	}

	m.SetDomainLimits("shared.test", rlimit.Limits{MemoryMB: 256})
	if err := m.StartDomain("shared.test"); err != nil {
		t.Fatalf("StartDomain: %v", err)
	}
	if n := errorLines(); n != 1 {
		t.Errorf("start: %d error lines about unenforced limits, want 1\n%s", n, buf.String())
	}

	changed, restart := m.UpdateDomainLimits("shared.test", rlimit.Limits{MemoryMB: 128})
	if !changed || restart {
		t.Errorf("UpdateDomainLimits = changed %v, restartNeeded %v; want true, false (no restart can apply them)", changed, restart)
	}
	if n := errorLines(); n != 2 {
		t.Errorf("update: %d error lines about unenforced limits, want 2\n%s", n, buf.String())
	}

	// Lifting the limits is not an error.
	if _, restart := m.UpdateDomainLimits("shared.test", rlimit.Limits{}); restart {
		t.Error("lifting limits on the shared pool asked for a restart")
	}
	if n := errorLines(); n != 2 {
		t.Errorf("after lifting limits: %d error lines, want still 2", n)
	}
}
