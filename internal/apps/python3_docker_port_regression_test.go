package apps

import (
	"os"
	"path/filepath"
	"testing"
)

// F73133 (regression): Debian and Ubuntu, and the panel's own "Python 3 + pip"
// package, install python3 and no python, so every auto-detected Python app,
// the demo included, died with "python: not found".
func TestDetectCommandUsesInstalledPython(t *testing.T) {
	detect := func(file string, bins ...string) string {
		bin, dir := t.TempDir(), t.TempDir()
		for _, b := range bins {
			if err := os.WriteFile(filepath.Join(bin, b), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		return detectCommand("python", dir)
	}
	if got := detect("app.py", "python", "python3"); got != "python app.py" {
		t.Fatalf("control: with python installed got %q", got)
	}
	if got := detect("app.py"); got != "python app.py" {
		t.Fatalf("control: with neither installed got %q", got)
	}
	t.Log("CONTROL OK")
	for file, want := range map[string]string{
		"app.py":    "python3 app.py",
		"manage.py": "python3 manage.py runserver 127.0.0.1:${PORT}",
	} {
		got := detect(file, "python3")
		t.Logf("EXPECTED: %q ACTUAL: %q", want, got)
		if got != want {
			t.Errorf("PROBLEM CONFIRMED: start command names a missing interpreter: %q", got)
		}
	}
}

// F73136 (regression): containers outlive a UWAS that was killed. The next
// start found the app's port held by its own leftover container, moved the app
// to another port for good, and only then removed that container.
func TestDockerStartKeepsPortHeldByOwnLeftover(t *testing.T) {
	start := func(foreign bool) (*Manager, int) {
		d := newStaleDocker(t)
		m := dockerTestManager(t, "web", nil)
		cname := containerName("web")
		if err := os.MkdirAll(filepath.Join(d.dir, "live"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d.dir, "live", cname), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		isPortFreeFn = func(port int) bool { // restored by newStaleDocker
			return port != 39998 || (!foreign && d.live(cname) != "old")
		}
		if err := m.Start("web"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Stop("web"); d.releaseWait("c1") })
		return m, m.Get("web").Port
	}
	if _, port := start(true); port == 39998 {
		t.Fatal("control: a port another program holds must be replaced")
	}
	t.Log("CONTROL OK")
	m, port := start(false)
	saved, err := m.store.Get("web")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("EXPECTED: port 39998 ACTUAL: %d, saved %d", port, saved.Port)
	if port != 39998 || saved.Port != 39998 {
		t.Fatalf("PROBLEM CONFIRMED: the app moved to port %d (saved %d) because of its own old container", port, saved.Port)
	}
}
