package database

import (
	"os"
	"os/exec"
	"testing"
)

// F73317: a host with only the client tools (for Docker or remote databases)
// was reported as an installed, stopped server: the page offered Start, which
// cannot work, and never Install.
func TestGetStatusClientOnlyHostHasNoServer(t *testing.T) {
	saveHooks(t)
	runtimeGOOS = "linux"
	osStatFn = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		if len(args) > 0 && args[0] == "--version" {
			return fakeCmd("mariadb from 11.4", 0)(name, args...)
		}
		return fakeCmd("", 1)(name, args...) // not running, no unit
	}
	execLookPathFn = lookPathFound("mariadb", "mariadb-admin", "mariadbd")
	if st := GetStatus(); !st.Installed || st.Running {
		t.Fatalf("control: stopped server: %+v", st)
	}
	t.Log("CONTROL OK")
	execLookPathFn = lookPathFound("mariadb", "mariadb-admin")
	if st := GetStatus(); st.Installed || st.Backend != "none" {
		t.Errorf("EXPECTED: not installed\nACTUAL: %+v\nPROBLEM CONFIRMED", st)
	}
}
