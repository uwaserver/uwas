package services

import (
	"os/exec"
	"testing"
)

func TestServiceStateF73883(t *testing.T) {

	old := execCommandFn
	defer func() { execCommandFn = old }()
	execCommandFn = systemctlExitCode("active", 0)
	c := checkService("ssh", "SSH")
	if c == nil || !c.Running {
		t.Fatal("control", c)
	}
	execCommandFn = systemctlExitCode("reloading", 0)
	got := checkService("ssh", "SSH")
	if got == nil {
		t.Fatal("service missing")
	}
	t.Log("EXPECTED: reloading service Runningtrue ACTUAL:", got.Running, got.Active)
	if !got.Running {
		t.Fatalf("incorrect service state: %+v", got)
	}

}
func TestServiceStateF73884(t *testing.T) {

	old := execCommandFn
	defer func() { execCommandFn = old }()
	state := "enabled"
	execCommandFn = func(_ string, args ...string) *exec.Cmd {
		if args[0] == "is-active" {
			return exec.Command("sh", "-c", "printf active")
		}
		return exec.Command("sh", "-c", "printf '%s' \"$1\"", "fake-systemctl", state)
	}
	c := checkService("ssh", "SSH")
	if c == nil || !c.Enabled {
		t.Fatal("control", c)
	}
	state = "enabled-runtime"
	got := checkService("ssh", "SSH")
	if got == nil {
		t.Fatal("service missing")
	}
	t.Log("EXPECTED: runtime-enabled service Enabledtrue ACTUAL:", got.Enabled)
	if !got.Enabled {
		t.Fatalf("incorrect service state: %+v", got)
	}

}
