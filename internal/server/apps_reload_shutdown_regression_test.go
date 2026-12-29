package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73525: a shutdown waited only for the app starts of the boot; an app that a
// reload was still starting came up after the server was gone.
func TestShutdownWaitsForAppsAReloadStarts(t *testing.T) {
	bin := t.TempDir()
	ended := filepath.Join(bin, "run-ended")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\n"+
		"case $1 in run) sleep 3; : > "+ended+"; echo c0ffee;; inspect) exit 1;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	s, mgr := bootServerWithApp(t)
	s.startRegisteredApps() // the boot is done
	if err := mgr.Register(&apps.App{Name: "slow", Runtime: apps.RuntimeDocker, Docker: apps.DockerSpec{Image: "x/y:1", ContainerPort: 80}}); err != nil {
		t.Fatal(err)
	}
	old := appsStartWait
	appsStartWait = 500 * time.Millisecond
	defer func() { appsStartWait = old }()
	s.startAppsAndResolve() // what a reload does last
	if _, err := os.Stat(ended); err == nil {
		t.Fatal("control: the slow app is already up")
	}
	s.stopApps()
	if _, err := os.Stat(ended); err != nil {
		t.Error("the shutdown ended while docker was still starting the app")
		for end := time.Now().Add(10 * time.Second); err != nil && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			_, err = os.Stat(ended)
		}
	}
	for _, i := range mgr.Instances() {
		if i.Running || i.Starting {
			t.Errorf("%s is still up after the shutdown", i.Name)
		}
	}
}
