package apps

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// running starts an app and returns its container's ID.
func (d *buildGateDocker) running(name string) string {
	d.t.Helper()
	d.register(name, 39997)
	if err := d.m.Start(name); err != nil {
		d.t.Fatal(err)
	}
	id := d.dockerID(name)
	d.t.Cleanup(func() {
		last := d.dockerID(name)
		_ = d.m.Stop(name)
		d.releaseWait(id)
		if last != "" && last != id {
			d.releaseWait(last)
		}
	})
	return id
}

// A restart stopped the app first and built its image afterwards: the app was
// down for the whole build, and stayed down when the build failed.
func TestDockerRestartBuildsBeforeStopping(t *testing.T) {
	d := newBuildGateDocker(t)
	old := d.running("rb")
	live := "live/" + containerName("rb")

	parked := make(chan error, 1)
	if err := os.WriteFile(filepath.Join(d.dir, "armed"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	go func() { parked <- d.m.Restart("rb") }()
	d.until("the build to park", func() bool { return fileExists(filepath.Join(d.dir, "building")) })
	if got := d.read(live); got != old {
		t.Errorf("container during the build = %q, want the running %q", got, old)
	}
	if err := d.releaseBuild(parked); err != nil {
		t.Fatal(err)
	}
	if got := d.read(live); got == old || got == "" {
		t.Errorf("container after the restart = %q, want a new one", got)
	}
}

func TestDockerRestartWithBrokenBuildKeepsRunning(t *testing.T) {
	d := newBuildGateDocker(t)
	old := d.running("rb")
	if err := os.WriteFile(filepath.Join(d.dir, "broken"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := d.m.Restart("rb"); err == nil {
		t.Error("a broken build was not reported")
	}
	if got := d.read("live/" + containerName("rb")); got != old || d.dockerID("rb") != old {
		t.Errorf("container = %q, want the running %q kept", got, old)
	}
}

// Stopped by the operator while the image is built, the app stays stopped.
func TestDockerStopDuringRestartBuildWins(t *testing.T) {
	d := newBuildGateDocker(t)
	d.running("rb")
	if err := os.WriteFile(filepath.Join(d.dir, "armed"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	parked := make(chan error, 1)
	go func() { parked <- d.m.Restart("rb") }()
	d.until("the build to park", func() bool { return fileExists(filepath.Join(d.dir, "building")) })
	if err := d.m.Stop("rb"); err != nil {
		t.Fatal(err)
	}
	if err := d.releaseBuild(parked); !errors.Is(err, ErrStoppedDuringBuild) {
		t.Errorf("Restart = %v", err)
	}
	if got := d.read("live/" + containerName("rb")); got != "" {
		t.Errorf("container %q runs after Stop", got)
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
