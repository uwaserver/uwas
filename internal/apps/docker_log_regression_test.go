package apps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// F73271: a container that died while UWAS waited for its port was reported as
// "(no log output captured)" although docker had the reason.
func TestWaitListeningReportsContainerLog(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
D=` + dir + `
case "$1" in
  run) touch $D/up; echo cafe01 ;;
  inspect) [ "$2" = "-f" ] && [ -f $D/up ] && echo true && exit 0; exit 1 ;;
  wait) while [ -f $D/up ]; do sleep 0.02; done ;;
  logs) echo "FATAL: DATABASE_URL is not set" >&2 ;;
  stop|rm) rm -f $D/up ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	mgr := NewManager(NewStore(filepath.Join(dir, "apps.d")), logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)
	if err := mgr.Register(&App{Name: "dk", Runtime: RuntimeDocker, WorkDir: filepath.Join(dir, "w"),
		Docker: DockerSpec{Image: "x", ContainerPort: 80}}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start("dk"); err != nil {
		t.Fatal(err)
	}
	t.Log("CONTROL OK")
	if err := os.Remove(filepath.Join(dir, "up")); err != nil { // the container exits
		t.Fatal(err)
	}
	err := mgr.WaitListening("dk", 1500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "process exited before binding") {
		t.Fatalf("control: %v", err)
	}
	if !strings.Contains(err.Error(), "DATABASE_URL is not set") {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED the container's last output, ACTUAL %v", err)
	}
}

// F73278: the list came out of a map, so pages of it repeated and skipped apps.
func TestInstancesAreSortedByName(t *testing.T) {
	mgr := NewManager(NewStore(t.TempDir()), nil)
	want := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	for i := len(want) - 1; i >= 0; i-- {
		if err := mgr.Register(&App{Name: want[i], Runtime: RuntimeCustom, Command: "true", WorkDir: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	for range 5 {
		var got []string
		for _, i := range mgr.Instances() {
			got = append(got, i.Name)
		}
		if strings.Join(got, "") != strings.Join(want, "") {
			t.Fatalf("PROBLEM CONFIRMED: EXPECTED %v ACTUAL %v", want, got)
		}
	}
}
