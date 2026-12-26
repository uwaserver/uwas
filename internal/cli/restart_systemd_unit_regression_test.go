//go:build linux

package cli

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// F72789: `uwas restart` only sent SIGTERM and relied on systemd to bring the
// server back. The unit `uwas install` writes has Restart=on-failure, and a
// SIGTERM shutdown is a clean exit, so the server stayed down.
func TestRestartAsksSystemdForItsOwnUnit(t *testing.T) {
	orig := installExecCommand
	t.Cleanup(func() { installExecCommand = orig })

	run := func(mainPID func(pid int) int, restartCmd string) (jobs int, done <-chan struct{}, err error) {
		pid, done := startNamed(t, "uwas-test")
		installExecCommand = func(name string, args ...string) *exec.Cmd {
			switch cmd := name + " " + strings.Join(args, " "); {
			case strings.HasPrefix(cmd, "systemctl show"):
				return exec.Command("echo", strconv.Itoa(mainPID(pid)))
			case cmd == "systemctl restart uwas":
				jobs++
				return exec.Command(restartCmd)
			}
			return exec.Command("true")
		}
		captureStdout(t, func() {
			err = (&RestartCommand{}).Run([]string{"--pid-file", writePID(t, pid), "--api-url", "http://127.0.0.1:1"})
		})
		return jobs, done, err
	}

	same := func(pid int) int { return pid }
	if jobs, _, err := run(same, "true"); jobs != 1 || err != nil {
		t.Errorf("systemd-managed server: %d restart jobs, err=%v; want 1, nil", jobs, err)
	}
	if _, _, err := run(same, "false"); err == nil {
		t.Error("failed systemctl restart reported as success")
	}
	// A server systemd does not run (MainPID 0, or another PID) still gets SIGTERM.
	for _, other := range []func(int) int{func(int) int { return 0 }, func(pid int) int { return pid + 1 }} {
		jobs, done, err := run(other, "true")
		if jobs != 0 || err != nil {
			t.Fatalf("unmanaged server: %d restart jobs, err=%v; want 0, nil", jobs, err)
		}
		<-done
	}
}
