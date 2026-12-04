package services

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// KnownServices is both the list the Services page shows and the allowlist for
// Start/Stop/Restart. It named PHP 8.1 through 8.5 only, so a host running
// php8.6-fpm had no row on the page and the actions on it were refused with
// ErrUnknownService (#160).

// recordSystemctl is a systemctl stand-in that reports every unit as active
// and enabled, and records each call.
func recordSystemctl(t *testing.T) *[]string {
	t.Helper()
	var calls []string
	withMock(t, func(_ string, args ...string) *exec.Cmd {
		calls = append(calls, strings.Join(args, " "))
		if len(args) > 0 && args[0] == "is-active" {
			return exec.Command("sh", "-c", "printf 'active\\n'")
		}
		if len(args) > 0 && args[0] == "is-enabled" {
			return exec.Command("sh", "-c", "printf 'enabled\\n'")
		}
		return exec.Command("sh", "-c", "exit 0")
	})
	return &calls
}

func TestPHP86FPMIsListed(t *testing.T) {
	withGOOS(t, "linux")
	recordSystemctl(t)

	var names []string
	for _, svc := range ListServices() {
		names = append(names, svc.Name)
	}
	t.Logf("EXPECTED: php8.6-fpm among the listed services\nACTUAL: %v", names)
	found := false
	for _, n := range names {
		if n == "php8.6-fpm" {
			found = true
		}
	}
	if !found {
		t.Error("php8.6-fpm is not listed by ListServices")
	}
}

func TestPHP86FPMActionsAreAllowed(t *testing.T) {
	calls := recordSystemctl(t)

	for name, fn := range map[string]func(string) error{
		"start":   StartService,
		"stop":    StopService,
		"restart": RestartService,
	} {
		if err := fn("php8.6-fpm"); err != nil {
			t.Errorf("%s php8.6-fpm: %v", name, err)
		}
	}
	// Start also enables, so four systemctl calls in all.
	if len(*calls) != 4 {
		t.Errorf("systemctl calls = %v, want 4 (start, enable, stop, restart)", *calls)
	}
}

// Control: the allowlist is still closed. Adding the version must not turn it
// into a pattern that accepts any php*-fpm or arbitrary name.
func TestServiceAllowlistStaysClosed(t *testing.T) {
	calls := recordSystemctl(t)

	for _, name := range []string{
		"php9.9-fpm",
		"php8.6-fpm.service",
		"php8.6-fpm; reboot",
		"php8.6",
		"nginx",
		"",
	} {
		for action, fn := range map[string]func(string) error{
			"start":   StartService,
			"stop":    StopService,
			"restart": RestartService,
		} {
			if err := fn(name); !errors.Is(err, ErrUnknownService) {
				t.Errorf("%s %q: err = %v, want ErrUnknownService", action, name, err)
			}
		}
	}
	if len(*calls) != 0 {
		t.Errorf("systemctl was run for refused names: %v", *calls)
	}
}
