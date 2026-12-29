package firewall

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeUFWSwitch is a ufw that only knows whether it is enabled; like the real
// one it keeps that state when UWAS goes away.
type fakeUFWSwitch struct {
	mu           sync.Mutex
	on           bool
	failDisables int
}

func (f *fakeUFWSwitch) enabled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on
}

func installFakeUFWSwitch(t *testing.T) (*fakeUFWSwitch, string) {
	t.Helper()
	f := &fakeUFWSwitch{}
	origCmd, origPath, origOS := execCommandFn, execLookPathFn, runtimeGOOS
	t.Cleanup(func() {
		ResumeRollback("")
		cancelRollback()
		execCommandFn, execLookPathFn, runtimeGOOS = origCmd, origPath, origOS
	})
	runtimeGOOS = "linux"
	execLookPathFn = func(string) (string, error) { return "/usr/sbin/ufw", nil }
	execCommandFn = func(name string, arg ...string) *exec.Cmd {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch strings.Join(arg, " ") {
		case "--force enable":
			f.on = true
		case "disable":
			if f.failDisables > 0 {
				f.failDisables--
				return exec.Command("false")
			}
			f.on = false
		}
		return exec.Command("true")
	}
	return f, filepath.Join(t.TempDir(), "firewall-rollback")
}

// killUWAS drops what a process loses when it dies.
func killUWAS() {
	rbMu.Lock()
	defer rbMu.Unlock()
	if rbTimer != nil {
		rbTimer.Stop()
	}
	rbTimer, rbDeadline = nil, time.Time{}
}

func waitUFWOff(t *testing.T, f *fakeUFWSwitch) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); f.enabled(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("PROBLEM CONFIRMED: the unconfirmed firewall stays enabled")
		}
	}
}

// F73590: the rollback lived in a timer only. UWAS restarting within the window
// left the firewall on for good, locking out the operator it was meant to save.
func TestRollbackSurvivesRestart(t *testing.T) {
	t.Run("restart within the window", func(t *testing.T) {
		f, path := installFakeUFWSwitch(t)
		ResumeRollback(path)
		if err := EnableWithRollback(time.Hour, nil); err != nil || !f.enabled() {
			t.Fatalf("control: %v, enabled %v", err, f.enabled())
		}
		killUWAS()
		ResumeRollback(path)
		if !f.enabled() {
			t.Fatal("disabled before the window was over")
		}
		if pending, _ := rollbackStatus(); !pending {
			t.Fatal("PROBLEM CONFIRMED: no rollback pending after the restart")
		}
		rbMu.Lock()
		rbTimer.Reset(0) // the time left is over
		rbMu.Unlock()
		waitUFWOff(t, f)
	})
	t.Run("restart after the window", func(t *testing.T) {
		f, path := installFakeUFWSwitch(t)
		ResumeRollback(path)
		if err := EnableWithRollback(time.Hour, nil); err != nil {
			t.Fatal(err)
		}
		killUWAS()
		// The hour passes while UWAS is down.
		past := strconv.FormatInt(time.Now().Add(-time.Second).UnixNano(), 10)
		if err := os.WriteFile(path, []byte(past), 0o600); err != nil {
			t.Fatal(err)
		}
		if !f.enabled() {
			t.Fatal("control: nothing should have disabled it")
		}
		ResumeRollback(path)
		if f.enabled() {
			t.Fatal("PROBLEM CONFIRMED: the unconfirmed firewall stays enabled")
		}
		killUWAS()
		f.on = true // by hand, later
		if found, _ := ResumeRollback(path); found || !f.enabled() {
			t.Fatal("a finished rollback ran again")
		}
	})
	for name, settle := range map[string]func(){
		"confirmed":           func() { ConfirmEnable() },
		"disabled by hand":    func() { _ = Disable() },
		"enabled without one": func() { _ = EnableWithRollback(0, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			f, path := installFakeUFWSwitch(t)
			ResumeRollback(path)
			if err := EnableWithRollback(time.Minute, nil); err != nil {
				t.Fatal(err)
			}
			settle()
			killUWAS()
			f.on = true
			if found, _ := ResumeRollback(path); found || !f.enabled() {
				t.Fatal("a settled rollback came back after the restart")
			}
		})
	}
	t.Run("confirmed after the restart", func(t *testing.T) {
		f, path := installFakeUFWSwitch(t)
		ResumeRollback(path)
		if err := EnableWithRollback(time.Minute, nil); err != nil {
			t.Fatal(err)
		}
		killUWAS()
		ResumeRollback(path)
		if !ConfirmEnable() || !f.enabled() {
			t.Fatal("the resumed rollback could not be confirmed")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("state left behind: %v", err)
		}
	})
	t.Run("clock set back", func(t *testing.T) {
		_, path := installFakeUFWSwitch(t)
		far := strconv.FormatInt(time.Now().AddDate(5, 0, 0).UnixNano(), 10)
		if err := os.WriteFile(path, []byte(far), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, left := ResumeRollback(path); left != maxRollbackResume {
			t.Fatalf("left = %v", left)
		}
	})
	t.Run("ufw busy", func(t *testing.T) {
		f, path := installFakeUFWSwitch(t)
		orig := rbRetryDelay
		rbRetryDelay = 20 * time.Millisecond
		t.Cleanup(func() { rbRetryDelay = orig })
		ResumeRollback(path)
		f.failDisables = 2
		if err := EnableWithRollback(20*time.Millisecond, nil); err != nil {
			t.Fatal(err)
		}
		waitUFWOff(t, f)
		for i := 0; i < 1000; i++ {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("state left behind")
	})
}
