package selfupdate

import (
	"errors"
	"reflect"
	"testing"
)

// F73137 (regression): the exec fallback ends this process without a shutdown,
// so the caller's child processes must be stopped right before it, started
// again when it fails, and left alone when systemd does the restart.
func TestRestartSelfStopsChildrenOnlyBeforeExec(t *testing.T) {
	origGOOS, origCtl, origExec := runtimeGOOS, systemctlRestartFn, syscallExecFn
	t.Cleanup(func() { runtimeGOOS, systemctlRestartFn, syscallExecFn = origGOOS, origCtl, origExec })
	runtimeGOOS = "linux"

	run := func(ctlErr, execErr error) []string {
		var steps []string
		systemctlRestartFn = func() ([]byte, error) { return nil, ctlErr }
		syscallExecFn = func(string, []string, []string) error { steps = append(steps, "exec"); return execErr }
		err := RestartSelf(func() func() {
			steps = append(steps, "stop")
			return func() { steps = append(steps, "start") }
		})
		if (err != nil) != (ctlErr != nil && execErr != nil) {
			t.Fatalf("RestartSelf error = %v", err)
		}
		return steps
	}
	failed := errors.New("failed")
	if got := run(nil, nil); got != nil {
		t.Errorf("systemd restart: steps %v, want none", got)
	}
	if got := run(failed, nil); !reflect.DeepEqual(got, []string{"stop", "exec"}) {
		t.Errorf("exec: steps %v, want stop, exec", got)
	}
	if got := run(failed, failed); !reflect.DeepEqual(got, []string{"stop", "exec", "start"}) {
		t.Errorf("failed exec: steps %v, want stop, exec, start", got)
	}
}
