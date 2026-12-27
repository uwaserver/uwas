package database

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// F73041: a database export left out scheduled events; backups include them.
func TestExportDatabaseIncludesEvents(t *testing.T) {
	saveHooks(t)
	execLookPathFn = lookPathFound("mariadb-dump")
	var args []string
	execCommandFn = func(_ string, a ...string) *exec.Cmd { args = a; return exec.Command("echo", "dump") }
	if _, err := ExportDatabase("shop"); err != nil || !slices.Contains(args, "--routines") {
		t.Fatalf("control: %v, args %v", err, args)
	}
	t.Log("CONTROL OK")
	if !slices.Contains(args, "--events") {
		t.Errorf("EXPECTED: --events\nACTUAL: %v\nPROBLEM CONFIRMED", args)
	}
	d := dockerExecCommandFn
	t.Cleanup(func() { dockerExecCommandFn = d })
	dockerExecCommandFn = func(_ string, a ...string) *exec.Cmd { args = a; return exec.Command("echo", "dump") }
	if _, err := DockerDBExport("c", "shop"); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(args[len(args)-1], " --events "); n != 2 {
		t.Errorf("EXPECTED: --events for both container clients\nACTUAL: %d in %q\nPROBLEM CONFIRMED", n, args[len(args)-1])
	}
}
