package apps

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// slowPullDocker makes `docker run` create its container only when the test
// releases it, as one that first has to pull the image does.
func slowPullDocker(t *testing.T) *buildGateDocker {
	t.Helper()
	d := newBuildGateDocker(t)
	script := strings.Replace(buildGateScript, "run)\n", `run)
  if [ -e "$D/slow" ]; then touch "$D/pulling.$$"; while [ ! -e "$D/pulled" ]; do sleep 0.02; done; sleep 0.0$((RANDOM % 5)); fi
`, 1)
	script = strings.Replace(script, "stop) ", `stop) [ -e "$D/slow" ] && sleep 0.3; `, 1)
	bin := strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))[0]
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.dir, "slow"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

func (d *buildGateDocker) pulls() int {
	m, _ := filepath.Glob(filepath.Join(d.dir, "pulling.*"))
	return len(m)
}

func (d *buildGateDocker) finishPull(name string, starts ...<-chan struct{}) {
	d.t.Helper()
	if err := os.WriteFile(filepath.Join(d.dir, "pulled"), nil, 0o644); err != nil {
		d.t.Fatal(err)
	}
	for _, c := range starts {
		<-c
	}
	id := d.dockerID(name)
	d.t.Cleanup(func() {
		_ = d.m.Stop(name)
		if id != "" {
			d.releaseWait(id)
		}
	})
	if got := d.read("live/" + containerName(name)); id == "" || got != id {
		d.t.Errorf("after the starts: manager tracks %q, container %q; want the same running one", id, got)
	}
}

func inBackground(f func()) <-chan struct{} {
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	return done
}

// F73573: a reload while an app's image was still being pulled started the app
// a second time; the first start then took the container name from the second
// and removed its own container as superseded, so the app stayed down.
func TestStartAllLeavesAppBeingStartedAlone(t *testing.T) {
	d := slowPullDocker(t)
	d.register("web", 39996)
	first := inBackground(func() { _ = d.m.Start("web") })
	d.until("the pull", func() bool { return d.pulls() == 1 })
	if i := d.m.Get("web"); i.Running || !i.Starting {
		t.Errorf("while starting: running=%v starting=%v", i.Running, i.Starting)
	}
	second := inBackground(d.m.StartAll)
	select {
	case <-second:
	case <-time.After(2 * time.Second):
		t.Error("StartAll started the app again")
	}
	d.finishPull("web", first, second)
	if i := d.m.Get("web"); !i.Running || i.Starting {
		t.Errorf("afterwards: running=%v starting=%v", i.Running, i.Starting)
	}
}

// F73573: stopped and started again during the pull, the new start met the name
// still taken by the old one.
func TestRestartDuringPullKeepsNewContainer(t *testing.T) {
	d := slowPullDocker(t)
	d.register("web", 39996)
	first := inBackground(func() { _ = d.m.Start("web") })
	d.until("the pull", func() bool { return d.pulls() == 1 })
	if err := d.m.Stop("web"); err != nil {
		t.Fatal(err)
	}
	var err error
	second := inBackground(func() { err = d.m.Start("web") })
	time.Sleep(300 * time.Millisecond) // the old code gets as far as its own pull
	d.finishPull("web", first, second)
	if err != nil {
		t.Errorf("the new start: %v", err)
	}
}

// F73574: only a start from the panel read the port an app announces in
// UWAS_PORT_FILE. After a boot, a reload or a crash the site went on to the
// port of the run before.
func TestAnnouncedPortAdoptedWithoutPanelStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	root := t.TempDir()
	script := filepath.Join(root, "app.sh")
	if err := os.WriteFile(script, []byte("sleep 0.7; n=$(cat "+root+"/n); echo $((n+1)) > "+root+"/n; echo $n > $UWAS_PORT_FILE; exec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "n"), []byte("45210\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := testManager(t, NewStore(filepath.Join(root, "apps.d")), nil)
	if err := m.Register(&App{Name: "rnd", Runtime: RuntimeNode, Command: "sh " + script, WorkDir: filepath.Join(root, "w", "rnd")}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.StopAll)
	wait := func(what string, port int) {
		t.Helper()
		want := "127.0.0.1:" + strconv.Itoa(port)
		for end := time.Now().Add(10 * time.Second); m.ListenAddrForPort("rnd", 0) != want; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: routed to %q, the app announced %s", what, m.ListenAddrForPort("rnd", 0), want)
			}
		}
	}
	m.StartAll()
	wait("boot", 45210)
	m.mu.RLock()
	pid := m.procs["rnd"].cmd.Process
	m.mu.RUnlock()
	_ = pid.Kill()
	wait("after a crash", 45211)
}
