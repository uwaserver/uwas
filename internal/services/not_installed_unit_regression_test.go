package services

import (
	"os/exec"
	"testing"
)

// oldSystemctl answers like systemctl before systemd 253, where `is-active` of
// a unit that does not exist prints "inactive" and exits 3, the same as for an
// installed unit that is stopped (systemd NEWS, CHANGES WITH 253). units maps
// an existing unit to its is-active word; every other name is not-found.
func oldSystemctl(units map[string]string, showFails bool) func(string, ...string) *exec.Cmd {
	return func(_ string, args ...string) *exec.Cmd {
		word, exists := units[args[len(args)-1]]
		switch {
		case args[0] == "is-active" && word == "active":
			return exec.Command("sh", "-c", "echo active")
		case args[0] == "is-active" && exists:
			return exec.Command("sh", "-c", "echo "+word+"; exit 3")
		case args[0] == "is-active":
			return exec.Command("sh", "-c", "echo inactive; exit 3")
		case args[0] == "show" && showFails:
			return exec.Command("sh", "-c", "exit 1")
		case args[0] == "show" && exists:
			return exec.Command("sh", "-c", "echo LoadState=loaded")
		case args[0] == "show":
			return exec.Command("sh", "-c", "echo LoadState=not-found")
		}
		return exec.Command("sh", "-c", "echo enabled")
	}
}

func listed() map[string]string {
	out := map[string]string{}
	for _, s := range ListServices() {
		out[s.Name] = s.Active
	}
	return out
}

// F73153: on systemd < 253 every service that is not installed was listed as
// stopped, and a running alias (mysql, sshd, crond) was never looked at.
func TestListServicesSkipsUnitsThatDoNotExist(t *testing.T) {
	origGOOS := runtimeGOOS
	runtimeGOOS = "linux"
	t.Cleanup(func() { runtimeGOOS = origGOOS })

	withMock(t, oldSystemctl(map[string]string{"mariadb": "active", "docker": "inactive", "ufw": "failed"}, false))
	got := listed()
	if got["mariadb"] != "active" || got["docker"] != "inactive" || got["ufw"] != "failed" {
		t.Fatalf("control: installed units = %v", got)
	}
	t.Log("CONTROL OK")
	t.Logf("EXPECTED: 3 installed services\nACTUAL: %d: %v", len(got), got)
	if len(got) != 3 {
		t.Errorf("services that are not installed are listed: %v", got)
	}

	withMock(t, oldSystemctl(map[string]string{"mysql": "active", "sshd": "active", "crond": "inactive"}, false))
	got = listed()
	t.Logf("EXPECTED: mysql active, sshd active, crond inactive\nACTUAL: %v", got)
	if len(got) != 3 || got["mysql"] != "active" || got["sshd"] != "active" || got["crond"] != "inactive" {
		t.Errorf("aliases hidden behind a unit that does not exist: %v", got)
	}

	// A `show` that fails says nothing about the unit: keep reporting it.
	withMock(t, oldSystemctl(map[string]string{"docker": "inactive"}, true))
	if got = listed(); got["docker"] != "inactive" {
		t.Errorf("failed show dropped an installed unit: %v", got)
	}
}
