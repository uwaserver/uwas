package apps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73271: UWAS keeps no log file for a container, so Logs of a Docker app were
// empty, or showed the image build, whatever the app printed.
func TestLogsOfDockerAppShowContainerOutput(t *testing.T) {
	bin := t.TempDir()
	stub := func(logs string) {
		t.Helper()
		script := "#!/bin/sh\n[ \"$1\" = logs ] && { " + logs + "; }\nexit 1\n"
		if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	h := logsTailSetup(t, "big-build.log", func(f *os.File) { _, _ = f.WriteString("BUILD OUTPUT") })
	stub("echo CONTAINER; exit 0")
	if got, _ := logsTailGet(h); got["log"] != "BUILD OUTPUT" || got["kind"] != "build" {
		t.Fatalf("control: native app: %v", got)
	}
	t.Log("CONTROL OK")

	mgr := h.deps.AppsManager()
	a, err := mgr.Store().Get("big")
	if err != nil {
		t.Fatal(err)
	}
	a.Runtime, a.Command, a.Docker = apps.RuntimeDocker, "", apps.DockerSpec{Image: "x", ContainerPort: 80}
	if err := mgr.Store().Save(a); err != nil {
		t.Fatal(err)
	}
	stub("echo out line; echo err line >&2; exit 0")
	got, _ := logsTailGet(h)
	if !strings.Contains(got["log"], "out line") || !strings.Contains(got["log"], "err line") || got["kind"] != "runtime" {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED the container's output, ACTUAL %v", got)
	}
	// Not running: the last build may be why, so it is shown too.
	if !strings.Contains(got["log"], "BUILD OUTPUT") {
		t.Errorf("build log missing for a stopped app: %v", got)
	}
	// No container (never started, or the build failed): the build log alone.
	stub("echo 'Error: No such container' >&2; exit 1")
	if got, _ := logsTailGet(h); got["log"] != "BUILD OUTPUT" || got["kind"] != "build" {
		t.Errorf("no container: %v", got)
	}
}
