package services

import (
	"os/exec"
	"slices"
	"testing"
)

// F73371: the list had only Debian's PHP units, no PostgreSQL, and showed (and
// restarted) containerd as "Docker" on a host without Docker.
func TestServicesOfRedHatPostgresAndContainerd(t *testing.T) {
	old, oldOS := execCommandFn, runtimeGOOS
	t.Cleanup(func() { execCommandFn, runtimeGOOS = old, oldOS })
	runtimeGOOS = "linux"
	var up []string
	execCommandFn = func(_ string, args ...string) *exec.Cmd {
		if slices.Contains(up, args[len(args)-1]) {
			return exec.Command("sh", "-c", "[ "+args[0]+" = is-enabled ] && echo enabled || echo active")
		}
		return exec.Command("sh", "-c", "exit 4")
	}
	listed := func(units ...string) map[string]string {
		up = units
		got := map[string]string{}
		for _, s := range ListServices() {
			got[s.Name] = s.Display
		}
		return got
	}
	if got := listed("docker", "containerd", "php8.4-fpm"); got["docker"] != "Docker" || got["php8.4-fpm"] == "" {
		t.Fatalf("control: %v", got)
	}
	t.Log("CONTROL OK")
	for _, unit := range []string{"php-fpm", "php84-php-fpm", "postgresql"} {
		if got := listed(unit); got[unit] == "" {
			t.Errorf("PROBLEM CONFIRMED: %s running: EXPECTED it in the list ACTUAL %v", unit, got)
		}
		if err := RestartService(unit); err != nil {
			t.Errorf("PROBLEM CONFIRMED: restart %s: EXPECTED ok ACTUAL %v", unit, err)
		}
	}
	for name, display := range listed("containerd") {
		t.Errorf("PROBLEM CONFIRMED: only containerd runs: EXPECTED no Docker ACTUAL %s shown as %q", name, display)
	}
}
