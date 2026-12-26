//go:build !windows

package apps

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func supUntil(t *testing.T, what string, limit time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Logf("not reached: %s", what)
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
	return true
}

func supMust(t *testing.T, what string, cond func() bool) {
	t.Helper()
	if !supUntil(t, what, 15*time.Second, cond) {
		t.Fatalf("setup: timed out waiting for %s", what)
	}
}

func supReport(t *testing.T, expected, actual string, bad bool) {
	t.Helper()
	if bad {
		t.Fatalf("expected %s, got %s", expected, actual)
	}
}

func supFreePorts(t *testing.T) {
	prev := isPortFreeFn
	isPortFreeFn = func(int) bool { return true }
	t.Cleanup(func() { isPortFreeFn = prev })
}

func supPid(path string) int {
	b, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

func supAlive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

const supCrashScript = `sleep 1061 &
echo $! > child.pid
while [ ! -e crash ]; do sleep 0.02; done
exit 1
`

func supCrashApp(t *testing.T, m *Manager, name string, port int) (wd string, child int) {
	wd = filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wd, "run.sh"), []byte(supCrashScript), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(&App{Name: name, Runtime: RuntimeCustom, Command: "sh run.sh", Port: port, WorkDir: wd}); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(name); err != nil {
		t.Fatal(err)
	}
	supMust(t, "child pid", func() bool { child = supPid(filepath.Join(wd, "child.pid")); return child > 0 })
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	return wd, child
}

// TestCrashedAppLeavesNoChildrenBehind: a child of a crashed app outlived it, holding the port the
// restart needs, and no Stop could reach it (F72859).
func TestCrashedAppLeavesNoChildrenBehind(t *testing.T) {
	supFreePorts(t)
	m := testManager(t, NewStore(t.TempDir()), nil)

	_, child := supCrashApp(t, m, "stopped", 45701)
	if err := m.Stop("stopped"); err != nil {
		t.Fatal(err)
	}
	supMust(t, "stopped app's child to exit", func() bool { return !supAlive(child) })

	wd, child := supCrashApp(t, m, "crashed", 45702)
	if err := os.WriteFile(filepath.Join(wd, "crash"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	supMust(t, "crash to be noticed", func() bool { return !m.Get("crashed").Running })
	if err := m.Stop("crashed"); err != nil {
		t.Fatal(err)
	}
	gone := supUntil(t, "crashed app's child to exit", time.Second, func() bool { return !supAlive(child) })
	supReport(t, "crashed run's child alive=false after the crash and Stop", fmt.Sprintf("alive=%v", !gone), !gone)
}

const supDocker = `#!/bin/bash
D="$FAKE_DOCKER_DIR"; [ -n "$D" ] || exit 1
mkdir -p "$D/live" "$D/exited"; printf '%s\n' "$*" >> "$D/log"
cmd="$1"; shift
case "$cmd" in
run)
  [ -e "$D/down" ] && { echo "Cannot connect to the Docker daemon" >&2; exit 125; }
  name=""; rm=""
  while [ $# -gt 0 ]; do case "$1" in
    --name) name="$2"; shift 2;;
    --rm) rm=1; shift;;
    -p|-v|-e) shift 2;; *) shift;; esac; done
  [ -e "$D/live/$name" ] || [ -e "$D/exited/$name" ] && { echo "name in use" >&2; exit 125; }
  n=$(( $(cat "$D/counter" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$D/counter"
  if [ -e "$D/broken" ]; then [ -n "$rm" ] || echo "c$n" > "$D/exited/$name";
  else echo "c$n" > "$D/live/$name"; fi
  echo "c$n";;
inspect) if [ "$1" = "-f" ]; then [ -e "$D/live/$3" ] && { echo true; exit 0; }; [ -e "$D/exited/$3" ] && { echo false; exit 0; }; fi; exit 1;;
logs) name="${@: -1}"
  if [ -e "$D/live/$name" ] || [ -e "$D/exited/$name" ]; then echo "boom: DATABASE_URL is not set" >&2; exit 0; fi
  echo "Error response from daemon: No such container: $name" >&2; exit 1;;
rm) for f in "$D"/live/* "$D"/exited/*; do [ -e "$f" ] || continue
    { [ "$(basename "$f")" = "${@: -1}" ] || [ "$(cat "$f")" = "${@: -1}" ]; } && rm -f "$f"; done;;
stop) for f in "$D"/live/*; do [ -e "$f" ] || continue
    { [ "$(basename "$f")" = "$1" ] || [ "$(cat "$f")" = "$1" ]; } && rm -f "$f"; done;;
wait) while grep -qsx "$1" "$D"/live/*; do sleep 0.02; done;;
esac
exit 0
`

type supDockerHost struct {
	t   *testing.T
	dir string
	m   *Manager
}

func newSupDocker(t *testing.T) *supDockerHost {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	bin, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(supDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_DIR", state)
	supFreePorts(t)
	return &supDockerHost{t: t, dir: state, m: testManager(t, NewStore(filepath.Join(state, "apps.d")), nil)}
}

func (d *supDockerHost) path(rel string) string { return filepath.Join(d.dir, rel) }

func (d *supDockerHost) read(rel string) string {
	b, _ := os.ReadFile(d.path(rel))
	return strings.TrimSpace(string(b))
}

func (d *supDockerHost) flag(rel string, on bool) {
	if on {
		if err := os.WriteFile(d.path(rel), nil, 0o644); err != nil {
			d.t.Fatal(err)
		}
		return
	}
	_ = os.Remove(d.path(rel))
}

func (d *supDockerHost) runs() int { return strings.Count("\n"+d.read("log"), "\nrun ") }

func (d *supDockerHost) register(name string, port int) {
	if err := d.m.Register(&App{Name: name, Runtime: RuntimeDocker, Port: port, WorkDir: d.path("work/" + name),
		Docker: DockerSpec{Image: "img:1", ContainerPort: 80}}); err != nil {
		d.t.Fatal(err)
	}
}

// exit makes the live container of an app exit, which ends its `docker wait`.
func (d *supDockerHost) exit(name string) {
	if err := os.Remove(d.path("live/" + containerName(name))); err != nil {
		d.t.Fatal(err)
	}
}

func (d *supDockerHost) running(name string) bool { return d.m.Get(name).Running }

// TestAutoRestartRetriesARefusedStart: one `docker run` refused while dockerd restarted ended
// supervision and left the app down for good (F72860).
func TestAutoRestartRetriesARefusedStart(t *testing.T) {
	d := newSupDocker(t)
	d.register("web", 45711)
	if err := d.m.Start("web"); err != nil {
		t.Fatal(err)
	}
	d.exit("web")
	supMust(t, "auto-restart with docker up", func() bool { return d.runs() == 2 && d.running("web") })

	d.flag("down", true) // dockerd restarting: its containers die, docker run is refused
	d.exit("web")
	supMust(t, "the refused auto-restart", func() bool { return d.runs() == 3 })
	d.flag("down", false)
	back := supUntil(t, "app back after docker recovered", 12*time.Second, func() bool { return d.running("web") })
	inst := d.m.Get("web")
	supReport(t, "running=true once docker is back (or crashloop_gave_up reported)",
		fmt.Sprintf("running=%v crashloop_gave_up=%v docker_run_calls=%d", inst.Running, inst.CrashloopGaveUp, d.runs()), !back)
}

var supUnregisterParked = regexp.MustCompile(`(?m)^goroutine \d+ \[sync\.[^\]]*\]:\n(?:.+\n)*?.*\(\*Manager\)\.(Unregister|Register)\(`)

func supReloadDuring(t *testing.T, m *Manager, op func() error) {
	dir := m.Store().Dir
	fifo := filepath.Join(dir, "zz-gate.yaml") // read last
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := make(chan error, 1)
	go func() { _, _, err := m.LoadAll(); loaded <- err }()
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0) // returns once Load reached the gate
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- op() }()
	supMust(t, "the operation to park behind the reload", func() bool { return supUnregisterParked.MatchString(stopLockStacks()) })
	_ = os.Remove(fifo)
	_, _ = w.WriteString("name: [\n")
	_ = w.Close()
	if err := <-loaded; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestAppDeletedDuringReloadStaysDeleted: a delete that overlapped a config reload was undone in
// memory: the app came back, was started, and had no file (F72861).
func TestAppDeletedDuringReloadStaysDeleted(t *testing.T) {
	_ = newSupDocker(t) // LoadAll's orphan sweep must not reach a real docker
	m := testManager(t, NewStore(t.TempDir()), nil)
	reg := func(n string, port int) {
		if err := m.Register(&App{Name: n, Runtime: RuntimeCustom, Command: "sleep 1062", Port: port, WorkDir: filepath.Join(t.TempDir(), "src")}); err != nil {
			t.Fatal(err)
		}
	}
	reg("control", 45721)
	if err := m.Unregister("control"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.LoadAll(); err != nil {
		t.Fatal(err)
	}
	if m.Get("control") != nil {
		t.Fatal("control: app deleted before a reload came back")
	}

	reg("gone", 45722)
	supReloadDuring(t, m, func() error { return m.Unregister("gone") })
	m.StartAll() // what the config reload does next
	inst := m.Get("gone")
	supReport(t, "deleted app not registered after the reload",
		fmt.Sprintf("registered=%v running=%v file=%v", inst != nil, inst != nil && inst.Running, m.Store().Exists("gone")), inst != nil)
}

// TestSpawnAbortedByStopIsReaped: a spawn overtaken by Stop was killed but never waited on
// (F72862).
func TestSpawnAbortedByStopIsReaped(t *testing.T) {
	supFreePorts(t)
	dir := t.TempDir()
	m := testManager(t, NewStore(filepath.Join(dir, "apps.d")), nil)
	if err := m.Register(&App{Name: "a", Runtime: RuntimeCustom, Command: "run", Port: 45731, WorkDir: filepath.Join(dir, "src")}); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(dir, "pid")
	hold := false
	atSpawn, locked := make(chan struct{}), make(chan struct{})
	prev := execCommandFn
	execCommandFn = func(string, ...string) *exec.Cmd {
		if hold {
			close(atSpawn)
			<-locked
		}
		return exec.Command("sh", "-c", "echo $$ > "+pidFile+"; exec sleep 1063")
	}
	defer func() { execCommandFn = prev }()

	if err := m.Start("a"); err != nil {
		t.Fatal(err)
	}
	pid := supPid(pidFile)
	if err := m.Stop("a"); err != nil {
		t.Fatal(err)
	}
	supMust(t, "stopped process to be reaped", func() bool { return !supAlive(pid) })
	_ = os.Remove(pidFile)

	hold = true
	started := make(chan error, 1)
	go func() { started <- m.Start("a") }()
	<-atSpawn
	m.mu.Lock() // the spawn cannot be registered until Stop's state change is in
	close(locked)
	supMust(t, "the spawn", func() bool { pid = supPid(pidFile); return pid > 0 })
	_ = m.stopLocked(m.procs["a"]) // Stop lands between the spawn and its registration
	m.mu.Unlock()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	reaped := supUntil(t, "aborted spawn to be reaped", time.Second, func() bool { return !supAlive(pid) })
	state := "reaped"
	if !reaped {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		state = "still in the process table: " + strings.Join(strings.Fields(string(b))[:3], " ")
	}
	supReport(t, "aborted spawn reaped", state, !reaped)
}

// TestDockerStartErrorCarriesContainerLog: --rm deleted a failed container with its log, so the start
// error only said "No such container" (F72863).
func TestDockerStartErrorCarriesContainerLog(t *testing.T) {
	d := newSupDocker(t)
	d.register("ok", 45741)
	d.register("bad", 45742)
	if err := d.m.Start("ok"); err != nil {
		t.Fatal(err)
	}
	d.flag("broken", true)
	err := d.m.Start("bad")
	if err == nil {
		t.Fatal("setup: a container that exited at once was reported started")
	}
	supReport(t, `the start error carries the container's log "boom: DATABASE_URL is not set"`,
		strings.ReplaceAll(err.Error(), "\n", " | "), !strings.Contains(err.Error(), "boom: DATABASE_URL"))
}

// Without --rm the container has to go by other means: Stop, the next Start and
// Unregister each remove it (F72863).
func TestDockerExitedContainerIsRemoved(t *testing.T) {
	d := newSupDocker(t)
	d.register("web", 45751)
	exited, live := "exited/"+containerName("web"), "live/"+containerName("web")

	d.flag("broken", true)
	if err := d.m.Start("web"); err == nil {
		t.Fatal("setup: broken container reported started")
	}
	if d.read(exited) == "" {
		t.Fatal("setup: exited container not kept")
	}
	d.flag("broken", false)
	if err := d.m.Start("web"); err != nil || d.read(exited) != "" || d.read(live) == "" {
		t.Fatalf("Start over an exited container: %v, exited %q, live %q", err, d.read(exited), d.read(live))
	}
	id := d.read(live)
	if err := d.m.Stop("web"); err != nil || d.read(live) != "" || !strings.Contains(d.read("log"), "rm -f -v "+id) {
		t.Fatalf("Stop left the container: %v\n%s", err, d.read("log"))
	}

	d.flag("broken", true)
	_ = d.m.Start("web")
	if err := d.m.Unregister("web"); err != nil || d.read(exited) != "" {
		t.Fatalf("Unregister left the exited container %q: %v", d.read(exited), err)
	}
}

// The retry is bounded: the last allowed failure reports the crash loop, and an
// explicit Start clears it (F72860).
func TestAutoRestartGivesUpVisibly(t *testing.T) {
	d := newSupDocker(t)
	d.register("web", 45752)
	d.m.mu.Lock()
	p := d.m.procs["web"]
	p.restartCount = crashloopMaxRestarts - 1
	stopCh := p.stopCh
	d.m.mu.Unlock()
	d.flag("down", true)
	d.m.autoRestart(p, stopCh, 0, d.m.startDocker)
	if inst := d.m.Get("web"); !inst.CrashloopGaveUp || inst.Running || d.runs() != 1 {
		t.Fatalf("after the last failed restart: %+v, runs %d", inst, d.runs())
	}
	d.flag("down", false)
	if err := d.m.Start("web"); err != nil || d.m.Get("web").CrashloopGaveUp {
		t.Fatalf("explicit Start after giving up: %v %+v", err, d.m.Get("web"))
	}
}
