package apps

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// F73373: apps were started and stopped one after another. UWAS starts them
// before it opens any port, so each app added at least half a second in which no
// site answered, and each one ignoring SIGTERM three seconds to a shutdown.
func TestStartAllAndStopAllDoNotAddUp(t *testing.T) {
	run := func(n int) (start, stop time.Duration) {
		dir := t.TempDir()
		m := NewManager(NewStore(filepath.Join(dir, "apps.d")), nil)
		for i := range n {
			wd := filepath.Join(dir, fmt.Sprint("app", i), "current")
			if err := osMkdirAllFn(wd, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := m.Register(&App{Name: fmt.Sprint("app", i), Runtime: "custom", Command: "sleep 60", WorkDir: wd}); err != nil {
				t.Fatal(err)
			}
		}
		t0 := time.Now()
		m.StartAll()
		start = time.Since(t0)
		up := 0
		for _, in := range m.Instances() {
			if in.Running {
				up++
			}
		}
		t0 = time.Now()
		m.StopAll()
		stop = time.Since(t0)
		if up != n {
			t.Fatalf("%d of %d apps running after StartAll", up, n)
		}
		for _, in := range m.Instances() {
			if in.Running {
				t.Fatalf("%s runs after StopAll", in.Name)
			}
		}
		return start, stop
	}
	one, _ := run(1)
	if one < 400*time.Millisecond || one > 2*time.Second {
		t.Fatalf("control: one app took %s to start", one)
	}
	t.Log("CONTROL OK")
	if six, _ := run(6); six > 4*one {
		t.Errorf("PROBLEM CONFIRMED: six apps: EXPECTED about as long as one (%s) ACTUAL %s", one, six)
	}
}

// The stop side, with apps that ignore SIGTERM.
func TestStopAllStopsAtTheSameTime(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(NewStore(filepath.Join(dir, "apps.d")), nil)
	for i := range 3 {
		wd := filepath.Join(dir, fmt.Sprint("app", i), "current")
		if err := osMkdirAllFn(wd, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wd, "run.sh"), []byte("trap '' TERM\nwhile :; do sleep 0.2; done\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := m.Register(&App{Name: fmt.Sprint("app", i), Runtime: "custom", Command: "sh run.sh", WorkDir: wd}); err != nil {
			t.Fatal(err)
		}
	}
	m.StartAll()
	t0 := time.Now()
	m.StopAll()
	took := time.Since(t0)
	for _, in := range m.Instances() {
		if in.Running {
			t.Fatalf("%s runs after StopAll", in.Name)
		}
	}
	t.Log("CONTROL OK")
	if took < 2*time.Second {
		t.Fatalf("control: the apps did not ignore SIGTERM (%s)", took)
	}
	if took > 2*gracefulStopTimeout {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED one grace period (%s) ACTUAL %s", gracefulStopTimeout, took)
	}
}
