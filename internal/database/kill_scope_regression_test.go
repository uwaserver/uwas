package database

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// F73044: repairing or removing the native server ran `pkill -9 mysqld` and
// `pkill -9 mariadbd`, which also match the servers inside Docker containers
// (UWAS database and site containers), so those were killed mid-write.
func TestNativeServerKillSparesContainers(t *testing.T) {
	saveHooks(t)
	runtimeGOOS = "linux"
	osMkdirAllFn = noopMkdirAll
	osRemoveAllFn = noopRemoveAll
	osStatFn = fakeStatNever
	execLookPathFn = lookPathNone
	runMySQLFn = func(string) (string, error) { return "", nil }
	var kills []string
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		if name == "pkill" {
			kills = append(kills, strings.Join(args, " "))
		}
		return exec.Command("false")
	}
	for name, fn := range map[string]func(){
		"repair":          func() { RepairService() },
		"stop":            func() { StopService() },
		"force uninstall": func() { ForceUninstall() },
	} {
		kills = nil
		fn()
		if len(kills) != 2 {
			t.Fatalf("control: %s ran %v, want both server names", name, kills)
		}
		t.Log("CONTROL OK")
		for _, k := range kills {
			if !strings.Contains(k, "--ns "+strconv.Itoa(os.Getpid())+" --nslist pid ") {
				t.Errorf("%s: EXPECTED: only processes of the host's PID namespace\nACTUAL: pkill %s\nPROBLEM CONFIRMED", name, k)
			}
		}
	}
}
