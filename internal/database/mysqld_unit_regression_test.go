package database

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// mysqldUnitHost fakes a host on which only the given unit exists.
func mysqldUnitHost(t *testing.T, unit string) *[]string {
	t.Helper()
	saveHooks(t)
	runtimeGOOS = "linux"
	osMkdirAllFn = noopMkdirAll
	osStatFn = fakeStatNever
	execLookPathFn = lookPathNone
	runMySQLFn = func(string) (string, error) { return "", nil }
	var ran []string
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		line := strings.Join(append([]string{name}, args...), " ")
		ran = append(ran, line)
		if name == "systemctl" {
			switch {
			case args[0] == "is-active" && args[1] == unit:
				return fakeOutputCmd("active\n", 0)
			case args[0] == "is-active":
				return fakeOutputCmd("inactive\n", 4)
			case args[1] != unit:
				return fakeOutputCmd("Unit not found.", 5)
			}
		}
		return fakeOutputCmd("", 0)
	}
	return &ran
}

// F73465: systemctl prints "inactive" for a unit that does not exist, so the
// diagnostics of every MySQL host said that mariadb is inactive. A repair did
// not know mysqld, the unit name on Red Hat, which start and stop do.
func TestDiagnosticsAndRepairKnowTheMySQLUnits(t *testing.T) {
	mysqldUnitHost(t, "mariadb")
	if d := DiagnoseService(); d["service_name"] != "mariadb" || d["service_status"] != "active" {
		t.Fatalf("control: %v", d)
	}
	if _, err := RepairService(); err != nil {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK")
	for _, unit := range []string{"mysql", "mysqld"} {
		ran := mysqldUnitHost(t, unit)
		if d := DiagnoseService(); d["service_name"] != unit || d["service_status"] != "active" {
			t.Errorf("EXPECTED: %s active\nACTUAL: %v %v\nPROBLEM CONFIRMED", unit, d["service_name"], d["service_status"])
		}
		if _, err := RepairService(); err != nil || !slices.Contains(*ran, "systemctl stop "+unit) {
			t.Errorf("EXPECTED: repair stops and starts %s\nACTUAL: %v\nPROBLEM CONFIRMED", unit, err)
		}
	}
	mysqldUnitHost(t, "none")
	if d := DiagnoseService(); d["service_status"] != "inactive" {
		t.Errorf("no server running: %v", d)
	}
}

// F73467: a new Debian or Ubuntu server has no package lists yet, and apt then
// knows no mariadb-server.
func TestInstallRefreshesPackageLists(t *testing.T) {
	for _, tc := range []struct {
		name            string
		lists, updateOK bool
	}{{"lists present", true, true}, {"no lists", false, true}, {"a broken extra source", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			saveHooks(t)
			runtimeGOOS = "linux"
			execLookPathFn = lookPathFound("apt", "apt-get")
			runMySQLFn = func(string) (string, error) { return "", nil }
			lists := tc.lists
			execCommandFn = func(name string, args ...string) *exec.Cmd {
				switch {
				case strings.HasPrefix(args[0], "update"):
					if !tc.updateOK {
						return fakeOutputCmd("E: broken", 100)
					}
					lists = true
				case args[0] == "install" && !lists:
					return fakeOutputCmd("E: Unable to locate package mariadb-server", 100)
				}
				return fakeOutputCmd("ok", 0)
			}
			if out, err := InstallMySQL(); err != nil {
				t.Errorf("EXPECTED: installed\nACTUAL: %v: %s\nPROBLEM CONFIRMED", err, out)
			}
		})
	}
}
