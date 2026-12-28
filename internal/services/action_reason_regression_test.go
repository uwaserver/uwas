package services

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// F73275: systemctl says on stderr why an action failed; only "exit status 1"
// reached the panel and the audit log.
func TestServiceActionErrorCarriesSystemctlReason(t *testing.T) {
	old := execCommandFn
	t.Cleanup(func() { execCommandFn = old })
	execCommandFn = func(string, ...string) *exec.Cmd { return exec.Command("true") }
	if err := RestartService("cron"); err != nil {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK")

	const reason = "Failed to restart cron.service: Unit cron.service is masked."
	execCommandFn = func(string, ...string) *exec.Cmd {
		return exec.Command("sh", "-c", "echo '"+reason+"' >&2; exit 1")
	}
	for name, fn := range map[string]func(string) error{"start": StartService, "stop": StopService, "restart": RestartService} {
		err := fn("cron")
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("%s: %v, want an ExitError", name, err)
		}
		if !strings.Contains(err.Error(), reason) {
			t.Errorf("PROBLEM CONFIRMED: %s: EXPECTED reason %q ACTUAL %q", name, reason, err)
		}
	}
}
