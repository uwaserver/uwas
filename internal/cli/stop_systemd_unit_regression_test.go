//go:build linux

package cli

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// F72809: `uwas stop` only sent SIGTERM; under the shipped unit's Restart=always
// systemd started the server again seconds after "UWAS stopped."
func TestStopAsksSystemdForItsOwnUnit(t *testing.T) {
	orig := installExecCommand
	t.Cleanup(func() { installExecCommand = orig })

	run := func(ofUnit bool, state, stopCmd string) (jobs int, done <-chan struct{}, err error) {
		pid, done := startNamed(t, "uwas-test")
		installExecCommand = func(name string, args ...string) *exec.Cmd {
			switch cmd := name + " " + strings.Join(args, " "); {
			case strings.Contains(cmd, "MainPID"):
				if !ofUnit {
					return exec.Command("echo", "0")
				}
				return exec.Command("echo", strconv.Itoa(pid))
			case strings.Contains(cmd, "ActiveState"):
				return exec.Command("echo", state)
			case cmd == "systemctl stop uwas":
				jobs++
				return exec.Command(stopCmd)
			}
			return exec.Command("true")
		}
		captureStdout(t, func() {
			err = (&StopCommand{}).Run([]string{"--pid-file", writePID(t, pid)})
		})
		return jobs, done, err
	}

	if jobs, _, err := run(true, "active", "true"); jobs != 1 || err != nil {
		t.Errorf("systemd-managed server: %d stop jobs, err=%v; want 1, nil", jobs, err)
	}
	if _, _, err := run(true, "active", "false"); err == nil {
		t.Error("failed systemctl stop reported as success")
	}
	// ExecStop of the unit is `uwas stop` itself: asking for another stop job
	// from inside it would wait for itself until TimeoutStopSec.
	if jobs, done, err := run(true, "deactivating", "true"); jobs != 0 || err != nil {
		t.Errorf("run as ExecStop: %d stop jobs, err=%v; want 0, nil", jobs, err)
	} else {
		<-done
	}
	if jobs, done, err := run(false, "inactive", "true"); jobs != 0 || err != nil {
		t.Errorf("server outside systemd: %d stop jobs, err=%v; want 0, nil", jobs, err)
	} else {
		<-done
	}
}
