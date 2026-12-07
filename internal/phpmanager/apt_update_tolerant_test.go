package phpmanager

import (
	"os/exec"
	"strings"
	"testing"
)

// #151: a failing apt-get update (label change, one 503 index) no longer stops
// the install, accepts only a label change, and a failing step reports apt's
// own error lines.
func TestRunCommandsAptUpdateTolerantAndReportsErrors(t *testing.T) {
	orig := installExecCommand
	defer func() { installExecCommand = orig }()
	var seen []string
	installExecCommand = func(name string, args ...string) *exec.Cmd {
		line := name + " " + strings.Join(args, " ")
		seen = append(seen, line)
		switch {
		case strings.HasPrefix(line, "apt-get update"):
			return exec.Command("sh", "-c", `echo "E: Failed to fetch https://ppa.example/Packages  503  Service Unavailable"; exit 100`)
		case strings.HasPrefix(line, "apt-get install"):
			return exec.Command("sh", "-c", `echo "E: Unable to locate package php9.9-fpm"; exit 100`)
		}
		return exec.Command("true")
	}
	out, err := runCommands([]string{"apt-get update", "apt-get install -y php9.9-fpm"})
	if len(seen) != 2 {
		t.Fatalf("apt-get update failure stopped the plan: ran %v", seen)
	}
	if !strings.Contains(seen[0], "Acquire::AllowReleaseInfoChange::Label=true") {
		t.Fatalf("apt-get update did not accept a label change: %q", seen[0])
	}
	if !strings.Contains(out, "warning: apt-get update failed") {
		t.Fatalf("no warning in output:\n%s", out)
	}
	if err == nil || !strings.Contains(err.Error(), "Unable to locate package php9.9-fpm") {
		t.Fatalf("install error = %v, want apt's E: line", err)
	}
}
