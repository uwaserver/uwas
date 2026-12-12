package apps

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// F72730: Manager.stop must release m.mu before running `docker stop` so
// ListenAddrForPort and Instances for other apps are not stalled.
func TestStopDockerDoesNotHoldManagerLockAcrossDockerStop(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stoppingMarker := filepath.Join(dir, "stopping")
	releaseMarker := filepath.Join(dir, "release")
	runningMarker := filepath.Join(dir, "running")

	fakeDocker := filepath.Join(binDir, "docker")
	script := fmt.Sprintf(`#!/bin/sh
case "$1" in
  run) touch %q; echo "deadbeef1234"; exit 0 ;;
  inspect) if [ -f %q ]; then echo "true"; exit 0; fi; exit 1 ;;
  ps) if [ -f %q ]; then echo "deadbeef1234"; fi; exit 0 ;;
  wait) while [ -f %q ]; do sleep 0.02; done; exit 0 ;;
  stop) touch %q; while [ ! -f %q ]; do sleep 0.02; done; rm -f %q; exit 0 ;;
  *) exit 0 ;;
esac
`, runningMarker, runningMarker, runningMarker, runningMarker, stoppingMarker, releaseMarker, runningMarker)
	if err := os.WriteFile(fakeDocker, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	mgr := NewManager(NewStore(filepath.Join(dir, "apps.d")), logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)

	if err := mgr.Register(&App{
		Name: "other", Runtime: RuntimeCustom, Command: "sleep 30", WorkDir: dir,
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Register(&App{
		Name: "dk", Runtime: RuntimeDocker, WorkDir: dir, Docker: DockerSpec{Image: "nginx:alpine", ContainerPort: 80},
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start("dk"); err != nil {
		t.Fatalf("Start dk: %v", err)
	}

	stopDone := make(chan error, 1)
	go func() { stopDone <- mgr.Stop("dk") }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(stoppingMarker); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	probeDone := make(chan struct{})
	go func() {
		_ = mgr.ListenAddrForPort("other", 0)
		_ = mgr.Instances()
		close(probeDone)
	}()

	select {
	case <-probeDone:
	case <-time.After(500 * time.Millisecond):
		_ = os.WriteFile(releaseMarker, []byte("go"), 0o644)
		<-stopDone
		t.Fatal("ListenAddrForPort stalled while docker stop was running")
	}

	_ = os.WriteFile(releaseMarker, []byte("go"), 0o644)
	if err := <-stopDone; err != nil {
		t.Fatalf("Stop dk: %v", err)
	}
}
