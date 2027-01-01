package apps

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/childenv"
	"github.com/uwaserver/uwas/internal/cronjob"
	"github.com/uwaserver/uwas/internal/logger"
)

// Testable hooks — overridden in tests.
var (
	execCommandFn = exec.Command
	osMkdirAllFn  = os.MkdirAll
	osOpenFileFn  = os.OpenFile
	osStatFn      = os.Stat
)

// isPortFreeFn checks whether 127.0.0.1:port can be bound. Replaceable
// in tests.
var isPortFreeFn = func(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// process is the in-memory runtime state for one supervised app. It is
// distinct from the App definition so the on-disk YAML stays a pure
// declarative artifact — the process struct owns transient state
// (PID, startedAt, stopCh) that should never round-trip to disk.
type process struct {
	name        string
	app         *App // immutable snapshot at register time
	runtimeKind Runtime
	command     string // resolved command for native runtimes
	port        int    // resolved listen port
	workDir     string
	env         map[string]string
	autoRestart bool

	cmd       *exec.Cmd // native runtimes
	dockerID  string    // docker container id (short, returned by `docker run -d`)
	startedAt time.Time
	stopCh    chan struct{}
	stopped   bool // set by stopLocked; guards close(stopCh) and aborts in-flight restarts

	// starting is the stopCh of the run whose start is in progress, nil when
	// none is. Building or pulling an image takes minutes (F73573).
	starting <-chan struct{}
	// containerMu is held while a start replaces the app's container, whose
	// name only one can have.
	containerMu sync.Mutex

	// Crashloop tracking: exponential backoff escalates with each
	// quick-succession crash so a permanently broken app doesn't
	// hammer the host at 2s intervals forever. The window resets
	// when an app stays up long enough to be considered "healthy"
	// (see crashloopHealthyWindow below).
	restartCount  int
	lastCrashAt   time.Time
	crashloopGave bool // true after we give up auto-restart entirely
}

// crashloopHealthyWindow is the uptime threshold beyond which a
// previously-crashing app is considered recovered. If a process stays
// up longer than this between exits, restartCount resets to 0 and the
// 2-second base backoff comes back.
const crashloopHealthyWindow = 30 * time.Second

// crashloopMaxRestarts is the consecutive-crash count after which the
// supervisor gives up auto-restart and leaves the app stopped. A perma-
// broken config (typo in command, missing dependency, port forever in
// use) would otherwise restart-spam the box.
const crashloopMaxRestarts = 10

// crashloopMaxBackoff caps the exponential backoff so an app that
// briefly crashed many times doesn't get stuck with hours of waiting
// once the underlying problem is fixed.
const crashloopMaxBackoff = 5 * time.Minute

// computeBackoff returns the next restart delay using exponential
// growth (2s, 4s, 8s, 16s, ...) capped at crashloopMaxBackoff. Caller
// owns the bookkeeping that increments restartCount.
func computeBackoff(restartCount int) time.Duration {
	if restartCount <= 0 {
		return 2 * time.Second
	}
	d := 2 * time.Second
	for i := 0; i < restartCount-1 && d < crashloopMaxBackoff; i++ {
		d *= 2
	}
	if d > crashloopMaxBackoff {
		d = crashloopMaxBackoff
	}
	return d
}

// Instance is the externally-visible runtime view of an app, returned
// to API callers. It blends the App definition with live process
// state.
type Instance struct {
	Name      string            `json:"name"`
	Runtime   Runtime           `json:"runtime"`
	Command   string            `json:"command,omitempty"`
	Port      int               `json:"port"`
	Ports     []int             `json:"ports,omitempty"`
	WorkDir   string            `json:"work_dir,omitempty"`
	PID       int               `json:"pid,omitempty"`
	Running   bool              `json:"running"`
	Starting  bool              `json:"starting,omitempty"` // a start is in progress
	Disabled  bool              `json:"disabled,omitempty"`
	Uptime    string            `json:"uptime,omitempty"`
	StartedAt *time.Time        `json:"started_at,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	// DockerImage is set when Runtime == RuntimeDocker; reported back
	// so the dashboard can show what's actually running.
	DockerImage string `json:"docker_image,omitempty"`

	// CrashloopGaveUp is true when the supervisor stopped attempting
	// auto-restarts because the app exited too many times in quick
	// succession. The dashboard renders this distinctly from a
	// user-initiated Stop — "supervisor backed off, fix it and click
	// Start" vs "you stopped this, click Start to restore".
	CrashloopGaveUp bool `json:"crashloop_gave_up,omitempty"`

	// RestartCount is the consecutive-crash counter; non-zero means
	// the app has been crash-looping recently even if it's now back
	// up. Lets the dashboard show "unstable" warnings.
	RestartCount int `json:"restart_count,omitempty"`
}

// State enumerates the lifecycle phases of an app, used so a reverse
// proxy can render a meaningful error instead of a generic 502 when
// the upstream is misconfigured.
type State int

const (
	// StateNotRegistered — no app file exists with this name.
	StateNotRegistered State = iota
	// StateStopped — the app is registered but not running (crashed,
	// manually stopped, disabled, or never started).
	StateStopped
	// StateRunning — process is up; ListenAddr is valid.
	StateRunning
)

// Manager supervises one or more standalone apps, persisting their
// definitions through a Store. It is the v0.6.0 successor to the
// domain-keyed appmanager.Manager.
//
// Lifecycle:
//
//	m := apps.NewManager(store, log)
//	m.LoadAll()        // reads /etc/uwas/apps.d, registers everything
//	m.StartAll()       // launches enabled apps
//	... operator API calls Register/Unregister/Start/Stop ...
//	m.StopAll()        // shutdown
type Manager struct {
	mu       sync.RWMutex
	store    *Store
	procs    map[string]*process // name → in-memory state
	nextPort int
	logger   *logger.Logger

	onPortChange func()
}

// SetOnPortChange sets what is called, without m's lock, after an app announced
// another port than the assigned one. Set it before starting apps.
func (m *Manager) SetOnPortChange(fn func()) {
	m.mu.Lock()
	m.onPortChange = fn
	m.mu.Unlock()
}

// NewManager constructs a manager backed by the given store. Pass a
// nil store to use one rooted at DefaultDir.
func NewManager(store *Store, log *logger.Logger) *Manager {
	if store == nil {
		store = NewStore("")
	}
	return &Manager{
		store:    store,
		procs:    make(map[string]*process),
		nextPort: 3001, // above common dev ports
		logger:   log,
	}
}

// Store returns the underlying persistence layer so callers (e.g. API
// handlers) can List/Get/Save without going through the supervisor for
// pure CRUD that doesn't need lifecycle effects.
func (m *Manager) Store() *Store { return m.store }

// LoadAll reads every app file from the store and registers them in
// memory. Already-registered apps are refreshed (re-pointed at the new
// on-disk snapshot) but NOT auto-restarted — callers that want to
// pick up command/port edits on a running app must call Restart
// explicitly after Save; the next Start applies them (F68801).
//
// Returned slice contains any per-file load errors (corrupt YAML,
// invalid schema, name mismatch). A non-nil error in the third return
// is a fatal-to-the-call problem (e.g. apps.d unreadable).
func (m *Manager) LoadAll() ([]*App, []error, error) {
	// Read under m.mu, which Unregister and Register's swap also hold: with a
	// list read before the lock, an app deleted meanwhile was registered again
	// and started by the StartAll that follows a config reload (F72861).
	m.mu.Lock()
	apps, skipErrs, err := m.store.Load()
	if err != nil {
		m.mu.Unlock()
		return nil, skipErrs, err
	}

	for _, a := range apps {
		if _, exists := m.procs[a.Name]; exists {
			// Existing process: refresh the immutable snapshot only.
			// Port/command/etc. of a RUNNING app are not hot-reloaded
			// because doing so would silently desync the in-memory
			// listen port from the actual process. Operator must
			// Restart to pick up.
			m.procs[a.Name].app = a
			continue
		}
		m.registerLocked(a)
	}
	m.mu.Unlock()

	// Orphan-container sweep runs AFTER the lock is released:
	// cleanupOrphanContainers reacquires m.mu.RLock() to enumerate
	// names, and docker CLI calls can stall for seconds. Holding the
	// write lock through that would block every API reader.
	m.cleanupOrphanContainers()

	return apps, skipErrs, nil
}

// Register adds or replaces an app in the manager and persists it.
// Stops the existing process if any (operator must explicitly Start
// after Register completes — semantics match systemctl enable, not
// start).
func (m *Manager) Register(a *App) error {
	if a == nil {
		return fmt.Errorf("apps: nil app")
	}
	if err := a.Validate(); err != nil {
		return err
	}

	// Persist first so a crash mid-register doesn't leave an in-memory
	// app with no on-disk record.
	if err := m.store.Save(a); err != nil {
		return err
	}

	// Stop the old process before swapping, with its grace window outside
	// m.mu as Stop does: under the lock it stalled every proxied request to
	// every app until the old process exited (F68800). While it winds down it
	// stays registered and running, so a Start in between is refused.
	m.mu.Lock()
	existing := m.procs[a.Name]
	m.mu.Unlock()
	if existing != nil {
		_ = m.stop(existing)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if current, ok := m.procs[a.Name]; ok {
		m.stopLocked(current) // already down unless restarted meanwhile
		delete(m.procs, a.Name)
	}
	m.registerLocked(a)
	return nil
}

// registerLocked is the in-memory half of Register. Caller MUST hold
// m.mu.Lock().
func (m *Manager) registerLocked(a *App) {
	port := a.Port

	// Auto-assign if unset, or if the requested port collides with
	// another managed app. Host-level conflicts are checked again at
	// Start time so stopped apps recover from orphaned children or
	// external processes that grabbed their old port.
	if port > 0 {
		for _, other := range m.procs {
			if other.name != a.Name && processExposesPort(other, port) {
				if m.logger != nil {
					m.logger.Warn("apps: requested port already used by another managed app, auto-assigning",
						"app", a.Name, "requested", port, "conflict", other.name)
				}
				port = 0
				break
			}
		}
	}
	if port == 0 {
		port = m.allocateFreePortLocked()
		a.Port = port
		// Persist the resolved port so the next boot reuses it instead
		// of re-allocating. Best-effort — failure to write back just
		// means the next start picks fresh.
		_ = m.store.Save(a)
	}

	cmd := a.Command
	if a.Runtime != RuntimeDocker && cmd == "" {
		cmd = detectCommand(string(a.Runtime), a.WorkDir)
	}

	// PM2-style default: auto-restart unless explicitly disabled.
	autoRestart := a.AutoRestart || !a.Disabled

	m.procs[a.Name] = &process{
		name:        a.Name,
		app:         a,
		runtimeKind: a.Runtime,
		command:     cmd,
		port:        port,
		workDir:     a.WorkDir,
		env:         a.Env.Map(),
		autoRestart: autoRestart,
		stopCh:      make(chan struct{}),
	}

	if m.logger != nil {
		m.logger.Info("apps: registered",
			"app", a.Name, "runtime", a.Runtime, "port", port, "command", cmd, "workdir", a.WorkDir)
	}
}

// applyDefinitionLocked re-derives what a run is started from (command, env,
// work dir, runtime, auto-restart, port) from p.app. LoadAll re-points p.app
// at the reloaded file but these were resolved only at registration, so an
// apps.d edit never reached a Restart — the app kept its old command, env and
// port until UWAS itself restarted (F68801). A requested port another app
// exposes is refused, keeping the current one, as registerLocked does. Caller
// holds m.mu for writing and p is not running.
func (m *Manager) applyDefinitionLocked(p *process) {
	a := p.app
	if a == nil {
		return
	}
	cmd := a.Command
	if a.Runtime != RuntimeDocker && cmd == "" {
		cmd = detectCommand(string(a.Runtime), a.WorkDir)
	}
	// Written only when changed: the docker path reads these without m.mu,
	// so an unchanged definition must not rewrite them under a racing start.
	if p.runtimeKind != a.Runtime {
		p.runtimeKind = a.Runtime
	}
	if p.command != cmd {
		p.command = cmd
	}
	if p.workDir != a.WorkDir {
		p.workDir = a.WorkDir
	}
	if env := a.Env.Map(); !maps.Equal(p.env, env) {
		p.env = env
	}
	if autoRestart := a.AutoRestart || !a.Disabled; p.autoRestart != autoRestart {
		p.autoRestart = autoRestart
	}
	if a.Port > 0 && a.Port != p.port {
		for _, other := range m.procs {
			if other != p && processExposesPort(other, a.Port) {
				if m.logger != nil {
					m.logger.Warn("apps: requested port already used by another managed app, keeping current",
						"app", p.name, "requested", a.Port, "current", p.port, "conflict", other.name)
				}
				a.Port = p.port
				return
			}
		}
		p.port = a.Port
	} else if a.Port == 0 {
		a.Port = p.port
	}
}

// allocateFreePortLocked walks forward from nextPort, skipping
// anything already claimed by another managed app or bound on
// 127.0.0.1. Caller MUST hold m.mu.Lock().
func (m *Manager) allocateFreePortLocked() int {
	const maxAttempts = 1000
	port := m.nextPort
	for i := 0; i < maxAttempts; i++ {
		taken := false
		for _, other := range m.procs {
			if processExposesPort(other, port) {
				taken = true
				break
			}
		}
		if !taken && isPortFreeFn(port) {
			m.nextPort = port + 1
			return port
		}
		port++
	}
	m.nextPort = port + 1
	return port
}

// Unregister stops the app and removes its YAML file. Idempotent.
func (m *Manager) Unregister(name string) error {
	// Grace window outside m.mu, as in Register (F68800).
	m.mu.Lock()
	existing := m.procs[name]
	isDocker := existing != nil && existing.runtimeKind == RuntimeDocker
	m.mu.Unlock()
	if existing != nil {
		_ = m.stop(existing)
	}
	if isDocker {
		removeContainer(containerName(name)) // an exited one kept for its log (F72863)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.procs[name]; ok {
		m.stopLocked(p) // already down unless restarted meanwhile
		delete(m.procs, name)
	}
	// Still under m.mu, so a concurrent LoadAll sees both or neither (F72861).
	return m.store.Delete(name)
}

// Start launches the app's process / container. Returns an error if
// the app isn't registered, is disabled, or fails to spawn.
//
// An explicit Start (operator action) clears the crashloop bookkeeping
// — the operator has presumably fixed whatever caused the previous
// failures, so the supervisor should give the app a fresh budget of
// retry slots instead of inheriting the "we gave up" state.
func (m *Manager) Start(name string) error {
	m.mu.Lock()
	p, ok := m.procs[name]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("apps: %s not registered", name)
	}
	if p.app != nil && p.app.Disabled {
		m.mu.Unlock()
		return fmt.Errorf("apps: %s is disabled — clear the disabled flag first", name)
	}
	if m.isRunning(p) {
		m.mu.Unlock()
		return fmt.Errorf("apps: %s already running", name)
	}
	m.applyDefinitionLocked(p)

	// Reset crashloop state — explicit Start means "operator has
	// addressed the problem". If the app still crashes, the counter
	// will climb again from zero.
	p.restartCount = 0
	p.crashloopGave = false
	// Install a fresh stop channel for this run. stopLocked() closes
	// stopCh once and never replaces it, so each new run needs its own
	// channel (and a cleared stopped flag).
	p.stopped = false
	stopCh := make(chan struct{})
	p.stopCh = stopCh
	p.starting = stopCh
	m.mu.Unlock()
	defer m.startEnded(p, stopCh)

	if p.runtimeKind != RuntimeCustom {
		if err := m.ensureStartPortAvailable(p); err != nil {
			return err
		}
	}

	if p.runtimeKind == RuntimeDocker {
		return m.startDocker(p, stopCh)
	}
	return m.startNative(p, stopCh)
}

// startEnded clears the mark of the start that belongs to stopCh.
func (m *Manager) startEnded(p *process, stopCh <-chan struct{}) {
	m.mu.Lock()
	if p.starting == stopCh {
		p.starting = nil
	}
	m.mu.Unlock()
}

// isStarting reports whether a start of p is in progress that nothing stopped.
// Caller holds m.mu.
func isStarting(p *process) bool { return p.starting != nil && !p.stopped }

// Stop terminates the app's process. Closes stopCh so the monitor
// goroutine doesn't auto-restart.
func (m *Manager) Stop(name string) error {
	m.mu.Lock()
	p, ok := m.procs[name]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("apps: %s not registered", name)
	}
	return m.stop(p)
}

// stop is the public-facing wrapper around stopLocked that grabs the
// lock for itself. For native runtimes the SIGTERM grace window runs
// outside m.mu: the reverse proxy reads ListenAddrForPort on every
// request, so holding the write lock through gracefulKill would stall
// traffic to every other app for the whole stop.
func (m *Manager) stop(p *process) error {
	m.mu.Lock()
	if !p.stopped {
		p.stopped = true
		close(p.stopCh)
	}
	if p.runtimeKind == RuntimeDocker {
		id := p.dockerID
		p.dockerID = ""
		name := p.name
		m.mu.Unlock()
		m.stopDockerContainer(name, id)
		return nil
	}
	cmd := p.cmd
	m.mu.Unlock()

	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if err := gracefulKill(cmd, p.name); err != nil {
		return fmt.Errorf("apps: kill %s: %w", p.name, err)
	}
	m.mu.Lock()
	if p.cmd == cmd {
		p.cmd = nil
	}
	m.mu.Unlock()
	if m.logger != nil {
		m.logger.Info("apps: stopped", "app", p.name)
	}
	return nil
}

// stopLocked is the actual kill path. Caller MUST hold m.mu.Lock().
// Returns nil if the process is already down.
//
// Native runtimes get a SIGTERM → 3-second grace → SIGKILL ladder so
// node/python/ruby/go apps with shutdown handlers (DB flush, queue
// drain, in-flight request completion) get a chance to clean up
// before the kernel takes them out. Pre-hardening we went straight
// to SIGKILL on every Stop, which was fine for hello-world demos
// but lost data for real workloads.
//
// Docker containers stay on `docker stop` which itself does
// SIGTERM-then-SIGKILL with the container's configured stop timeout.
func (m *Manager) stopLocked(p *process) error {
	// Signal the monitor/watcher to skip auto-restart. Close stopCh
	// exactly once and mark the proc stopped; do NOT replace the channel.
	// Replacing it would race with an in-flight auto-restart that
	// snapshots p.stopCh in startNative/startDocker — the restart would
	// watch the fresh channel while this close lands on the old one,
	// resurrecting an app the operator just stopped. Start() installs a
	// fresh stopCh for the next run; the stopped flag makes any restart
	// racing with this Stop abort (see startNative/startDocker).
	if !p.stopped {
		p.stopped = true
		close(p.stopCh)
	}

	if p.runtimeKind == RuntimeDocker {
		return m.stopDockerLocked(p)
	}
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	if err := gracefulKill(p.cmd, p.name); err != nil {
		return fmt.Errorf("apps: kill %s: %w", p.name, err)
	}
	p.cmd = nil
	if m.logger != nil {
		m.logger.Info("apps: stopped", "app", p.name)
	}
	return nil
}

func (m *Manager) ensureStartPortAvailable(p *process) error {
	if p.port <= 0 {
		return nil
	}
	if isPortFreeFn(p.port) {
		return nil
	}
	if p.runtimeKind == RuntimeDocker {
		// A UWAS that was killed leaves the app's container running on this
		// port. startDocker removes it anyway; do it before giving up the port
		// that routes and firewalls may name (F73136).
		removeContainer(containerName(p.name))
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Re-check under the write lock in case a concurrent start/stop
	// changed the world while we were waiting.
	if isPortFreeFn(p.port) {
		return nil
	}

	oldPort := p.port
	newPort := m.allocateFreePortLocked()
	p.port = newPort
	if p.app != nil {
		p.app.Port = newPort
		if err := m.store.Save(p.app); err != nil {
			p.port = oldPort
			p.app.Port = oldPort
			return fmt.Errorf("apps: %s: port %d is already in use and saving replacement port %d failed: %w",
				p.name, oldPort, newPort, err)
		}
	}

	if m.logger != nil {
		m.logger.Warn("apps: port already in use, auto-assigned replacement",
			"app", p.name, "old_port", oldPort, "new_port", newPort)
	}
	return nil
}

// Restart is Stop + brief settle + Start. The settle interval matches
// the legacy appmanager so behavior stays familiar.
func (m *Manager) Restart(name string) error {
	if err := m.Prebuild(name); err != nil {
		return err
	}
	_ = m.Stop(name)
	time.Sleep(500 * time.Millisecond)
	return m.Start(name)
}

// StartAll launches every non-disabled registered app. Called once on
// daemon boot after LoadAll. Errors are logged but don't abort the
// loop — one bad app shouldn't keep the others down.
func (m *Manager) StartAll() {
	m.mu.RLock()
	names := make([]string, 0, len(m.procs))
	for n, p := range m.procs {
		if p.app != nil && p.app.Disabled {
			continue
		}
		// Started again, an app whose image is still being pulled lost its
		// container to the first start and stayed down (F73573).
		if m.isRunning(p) || isStarting(p) {
			continue
		}
		names = append(names, n)
	}
	m.mu.RUnlock()

	eachApp(names, func(n string) {
		if err := m.Start(n); err != nil && m.logger != nil {
			m.logger.Error("apps: start failed", "app", n, "error", err)
		}
	})
}

// eachApp runs fn for every name, a few at a time, and waits for all. One after
// the other, the start checks and stop grace periods added up over the apps and
// held back the server's start and shutdown (F73373).
func eachApp(names []string, fn func(name string)) {
	slots := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, n := range names {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			fn(n)
		}()
	}
	wg.Wait()
}

// StopAll stops every running app. Best-effort.
func (m *Manager) StopAll() {
	m.mu.RLock()
	names := make([]string, 0, len(m.procs))
	for n := range m.procs {
		names = append(names, n)
	}
	m.mu.RUnlock()

	eachApp(names, func(n string) { _ = m.Stop(n) })
}

// Instances returns a snapshot of every registered app's runtime view.
func (m *Manager) Instances() []Instance {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Build the instance values while holding the lock — reading p.cmd,
	// p.startedAt etc. after RUnlock races with monitorNative/watchDocker.
	out := make([]Instance, 0, len(m.procs))
	for _, p := range m.procs {
		out = append(out, m.instanceFromProcess(p))
	}
	// The API pages through this list; map order repeated and skipped apps.
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns the runtime view of a single app, or nil if unregistered.
func (m *Manager) Get(name string) *Instance {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.procs[name]
	if !ok {
		return nil
	}
	i := m.instanceFromProcess(p)
	return &i
}

func (m *Manager) instanceFromProcess(p *process) Instance {
	var env map[string]string
	if p.env != nil {
		env = make(map[string]string, len(p.env))
		for key, value := range p.env {
			env[key] = value
		}
	}
	inst := Instance{
		Name:            p.name,
		Runtime:         p.runtimeKind,
		Command:         p.command,
		Port:            p.port,
		Ports:           exposedPortsForProcess(p),
		WorkDir:         p.workDir,
		Env:             env,
		Starting:        isStarting(p),
		CrashloopGaveUp: p.crashloopGave,
		RestartCount:    p.restartCount,
	}
	if p.app != nil {
		inst.Disabled = p.app.Disabled
		if p.runtimeKind == RuntimeDocker {
			inst.DockerImage = p.app.Docker.Image
		}
	}
	if p.runtimeKind == RuntimeDocker {
		if p.dockerID != "" {
			inst.Running = true
			t := p.startedAt
			inst.StartedAt = &t
			inst.Uptime = time.Since(p.startedAt).Truncate(time.Second).String()
		}
		return inst
	}
	if p.cmd != nil && p.cmd.Process != nil {
		inst.Running = true
		inst.PID = p.cmd.Process.Pid
		t := p.startedAt
		inst.StartedAt = &t
		inst.Uptime = time.Since(p.startedAt).Truncate(time.Second).String()
	}
	return inst
}

// isRunning reports whether the process is live. Caller must hold m.mu.
func (m *Manager) isRunning(p *process) bool {
	if p.runtimeKind == RuntimeDocker {
		return p.dockerID != ""
	}
	return p.cmd != nil && p.cmd.Process != nil
}

// isSameProcessRunning reports whether the registered process pointer is
// still the same app start that the caller is probing, and whether it is live.
func (m *Manager) isSameProcessRunning(name string, expected *process) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.procs[name]
	if !ok || p != expected {
		return false
	}
	return m.isRunning(p)
}

// ListenAddr returns the 127.0.0.1:port a domain's reverse proxy
// should target when forwarding to the named app. Empty when the app
// is unregistered OR registered-but-stopped — the proxy uses the
// empty return as its "tell the user the app is down" signal.
func (m *Manager) ListenAddr(name string) string {
	return m.ListenAddrForPort(name, 0)
}

// ListenAddrForPort returns the loopback address for either the app's
// primary port (requestedPort <= 0) or one of its declared additional ports.
// Empty means the app is not currently routable.
func (m *Manager) ListenAddrForPort(name string, requestedPort int) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.procs[name]
	if !ok {
		return ""
	}
	if !m.isRunning(p) {
		return ""
	}
	port := p.port
	if requestedPort > 0 {
		if !processExposesPort(p, requestedPort) {
			return ""
		}
		port = requestedPort
	}
	return fmt.Sprintf("127.0.0.1:%d", port)
}

func exposedPortsForProcess(p *process) []int {
	if p == nil {
		return nil
	}
	seen := map[int]bool{}
	extraCount := 0
	if p.app != nil {
		extraCount = len(p.app.Ports)
	}
	out := make([]int, 0, 1+extraCount)
	if p.port > 0 {
		out = append(out, p.port)
		seen[p.port] = true
	}
	if p.app != nil {
		for _, port := range p.app.Ports {
			if port <= 0 || seen[port] {
				continue
			}
			out = append(out, port)
			seen[port] = true
		}
	}
	return out
}

func processExposesPort(p *process, port int) bool {
	for _, exposed := range exposedPortsForProcess(p) {
		if exposed == port {
			return true
		}
	}
	return false
}

// Stats describes resource usage for one supervised app. Fields are
// zero when the app is stopped, when the platform doesn't expose the
// data (CPU% on non-Linux), or when reading procfs fails.
type Stats struct {
	Name      string  `json:"name"`
	PID       int     `json:"pid,omitempty"`
	Running   bool    `json:"running"`
	CPUPct    float64 `json:"cpu_percent"`
	MemoryRSS int64   `json:"memory_rss"` // bytes resident
	MemoryVMS int64   `json:"memory_vms"` // bytes virtual
	Uptime    string  `json:"uptime,omitempty"`
}

// Stats returns the runtime resource usage for the named app. Native
// runtimes get CPU%/RSS from /proc on Linux; docker runtimes get the
// same from `docker stats --no-stream`. On unsupported platforms or
// missing data, fields are zero — the caller handles "no signal"
// gracefully rather than getting an error.
func (m *Manager) Stats(name string) *Stats {
	m.mu.RLock()
	p, ok := m.procs[name]
	if !ok {
		m.mu.RUnlock()
		return nil
	}

	s := &Stats{Name: name}
	if !m.isRunning(p) {
		m.mu.RUnlock()
		return s
	}
	s.Running = true
	s.Uptime = time.Since(p.startedAt).Truncate(time.Second).String()

	if p.runtimeKind == RuntimeDocker {
		dockerID := p.dockerID
		m.mu.RUnlock()
		s.CPUPct, s.MemoryRSS = readDockerStats(dockerID)
		return s
	}

	pid := 0
	if p.cmd != nil && p.cmd.Process != nil {
		pid = p.cmd.Process.Pid
	}
	m.mu.RUnlock()
	if pid != 0 {
		s.PID = pid
		s.CPUPct, s.MemoryRSS, s.MemoryVMS = readAppStats(pid)
	}
	return s
}

// WaitListening blocks until 127.0.0.1:port accepts a TCP connection
// for the named app, OR the timeout elapses, OR the process exits.
// Returns nil only when the connect succeeds — the post-start health
// signal the deploy flow uses to upgrade "started" to "actually
// reachable".
//
// Skipped for the `custom` runtime: operator-defined workloads
// (cron-like batch jobs, queue workers, anything not serving HTTP)
// have no obligation to listen on a port and would always fail this
// probe. Custom runtimes are the operator's explicit "I know what
// I'm doing" escape hatch.
func (m *Manager) WaitListening(name string, timeout time.Duration) error {
	m.mu.RLock()
	p, ok := m.procs[name]
	if !ok {
		m.mu.RUnlock()
		return fmt.Errorf("apps: %s not registered", name)
	}
	runtimeKind := p.runtimeKind
	port := p.port
	workDir := p.workDir
	appName := p.name
	m.mu.RUnlock()
	if runtimeKind == RuntimeCustom {
		// Don't gate "deploy ok" on a port for custom runtimes.
		return nil
	}
	if port <= 0 {
		return fmt.Errorf("apps: %s has no port assigned", name)
	}

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	portFile := runtimePortFile(workDir, appName)
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		if discoveredPort, ok := readRuntimePortFile(portFile); ok && discoveredPort != port {
			if err := m.adoptDiscoveredPort(p, discoveredPort); err != nil {
				return err
			}
			port = discoveredPort
			addr = fmt.Sprintf("127.0.0.1:%d", port)
		}

		// If the process died while we were waiting, bail with a
		// useful error rather than burning the full timeout. The
		// monitor goroutine sets p.cmd = nil (native) or p.dockerID
		// = "" (docker) on exit.
		if !m.isSameProcessRunning(name, p) {
			tail := ""
			if runtimeKind != RuntimeDocker {
				logPath := filepath.Join(filepath.Dir(workDir), "logs", appName+".log")
				tail = tailLogFile(logPath, 2048)
			} else if out, ok := ContainerLog(appName, 50, 2048); ok {
				tail = strings.TrimSpace(out)
			}
			if tail == "" {
				tail = "(no log output captured)"
			}
			return fmt.Errorf("apps: %s: process exited before binding to port %d. Log tail:\n%s",
				appName, port, tail)
		}

		conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("apps: %s: still not listening on %s after %s — app may be binding to a different interface (use 127.0.0.1 or 0.0.0.0), startup may be slower than the probe window (raise the app's startup_timeout, or move migrations/installs/builds into the build command), or a random-port app did not write its port to UWAS_PORT_FILE; the process keeps running",
		name, addr, timeout)
}

func runtimePortFile(workDir, appName string) string {
	if workDir == "" || appName == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(workDir), "run", appName+".port")
}

func readRuntimePortFile(path string) (int, bool) {
	if path == "" {
		return 0, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return 0, false
	}
	port, err := strconv.Atoi(value)
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	return port, true
}

func (m *Manager) adoptDiscoveredPort(p *process, port int) error {
	changed, err := m.adoptPort(p, port)
	if changed {
		m.mu.RLock()
		notify := m.onPortChange
		m.mu.RUnlock()
		if notify != nil {
			notify()
		}
	}
	return err
}

func (m *Manager) adoptPort(p *process, port int) (changed bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if p == nil {
		return false, fmt.Errorf("apps: discovered port %d but process is gone", port)
	}
	if m.procs[p.name] != p {
		return false, fmt.Errorf("apps: %s discovered port %d but process was replaced or removed", p.name, port)
	}
	if p.port == port {
		return false, nil
	}
	for _, other := range m.procs {
		if other != p && processExposesPort(other, port) {
			return false, fmt.Errorf("apps: %s discovered port %d but it is already owned by app %s", p.name, port, other.name)
		}
	}

	oldPort := p.port
	p.port = port
	if p.app != nil {
		p.app.Port = port
		if err := m.store.Save(p.app); err != nil {
			p.port = oldPort
			p.app.Port = oldPort
			return false, fmt.Errorf("apps: %s discovered port %d but saving app config failed: %w", p.name, port, err)
		}
	}
	if m.logger != nil {
		m.logger.Info("apps: adopted discovered runtime port", "app", p.name, "old_port", oldPort, "new_port", port)
	}
	return true, nil
}

// watchPortFile adopts the port an app writes to its port file. WaitListening
// does so only for the starts the panel makes; after a boot, a reload or a
// crash the site went on to the port of the run before (F73574).
func (m *Manager) watchPortFile(p *process, cmd *exec.Cmd, path string, wait time.Duration) {
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(portFilePoll) {
		m.mu.RLock()
		current := p.cmd == cmd
		m.mu.RUnlock()
		if !current {
			return
		}
		if port, ok := readRuntimePortFile(path); ok {
			if err := m.adoptDiscoveredPort(p, port); err != nil && m.logger != nil {
				m.logger.Warn("apps: announced port not used", "app", p.name, "error", err)
			}
			return
		}
	}
}

const portFilePoll = 200 * time.Millisecond

// State reports the lifecycle phase. Mirrors appmanager.State to keep
// the proxy diagnostic code uniform across both managers during the
// deprecation window.
func (m *Manager) State(name string) State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.procs[name]
	if !ok {
		return StateNotRegistered
	}
	if !m.isRunning(p) {
		return StateStopped
	}
	return StateRunning
}

// App output (stack traces, startup banners, build output) can carry secrets,
// and under a root UWAS the other local accounts include the tenant PHP
// workers: app and build logs are created 0600 in a 0750 directory (F48301).
const (
	appLogDirMode  = 0o750
	appLogFileMode = 0o600
)

// appLogMaxBytes is the size past which openAppLog moves the existing log
// aside (to <log>.1, replacing an older one) instead of appending to it. The
// log was append-only and never rotated, so a noisy app or a crash loop grew
// it until the disk filled (F57002).
var appLogMaxBytes int64 = 50 << 20

// openAppLog opens an app or build log for appending, private to UWAS. A file
// an older release created 0644 is tightened; an existing directory is left
// alone (with a custom work_dir it is a sibling the operator owns).
func openAppLog(path string) (*os.File, error) {
	if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() && st.Size() > appLogMaxBytes {
		if os.Rename(path, path+".1") == nil {
			_ = os.Chmod(path+".1", appLogFileMode)
		}
	}
	f, err := osOpenFileFn(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, appLogFileMode)
	if err != nil {
		return nil, err
	}
	_ = f.Chmod(appLogFileMode)
	return f, nil
}

// startNative spawns a native runtime via /bin/sh -c (or cmd /C on
// Windows). Mirrors the appmanager flow: ${PORT} substitution, PORT/
// HOST/NODE_ENV env, log file under <workdir>/../logs/<name>.log,
// monitor goroutine for auto-restart, plus a 500ms post-launch
// liveness probe that surfaces immediate crashes synchronously with
// the last 4KB of log output. Without that probe an app that exits
// during boot (missing dependency, port collision inside the process,
// thrown unhandled exception) is reported as "started ok" and only
// shows up later via polling — the deploy UX described as "zero
// errors" depends on the create call seeing the real outcome.
func (m *Manager) startNative(p *process, expectedStopCh <-chan struct{}) error {
	// p.port is reassigned under m.mu by the port-allocation paths, and Start
	// re-derives command/workDir/env from a reloaded definition (F68801), so
	// snapshot them once under the lock and use the local copies throughout to
	// avoid a data race with a concurrent (re)start.
	m.mu.RLock()
	port := p.port
	command, workDir, env, runtimeKind := p.command, p.workDir, p.env, p.runtimeKind
	// A spawn already superseded (Stop, or a newer Start's stopCh) must not touch
	// the live run's files: the port file below is the one that run announced
	// its port through.
	superseded := p.stopped || p.stopCh != expectedStopCh
	m.mu.RUnlock()
	if superseded {
		return nil
	}
	if command == "" {
		return fmt.Errorf("apps: %s: no start command set for runtime %q and nothing recognizable in workdir %s — %s",
			p.name, runtimeKind, workDir, detectHint(string(runtimeKind)))
	}
	// R17-001 fix: reject commands with dangerous shell metacharacters before exec.
	if err := cronjob.ValidateShellCommand(command); err != nil {
		return fmt.Errorf("invalid command: %w", err)
	}

	cmdStr := strings.ReplaceAll(command, "${PORT}", fmt.Sprintf("%d", port))
	if err := validateShellCommand(cmdStr); err != nil {
		return fmt.Errorf("apps: %s: invalid command: %w", p.name, err)
	}

	// Ensure workdir exists — auto-assigned paths under DataRoot may
	// not have been created yet when an operator registers an app via
	// API before pushing source.
	_ = osMkdirAllFn(workDir, 0755)

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = execCommandFn("cmd", "/C", cmdStr)
	} else {
		cmd = execCommandFn("sh", "-c", cmdStr)
	}
	configureProcessGroup(cmd)
	cmd.Dir = workDir

	portFile := runtimePortFile(workDir, p.name)
	// The app runs tenant code, so it must not inherit UWAS's own secrets
	// (admin key, DNS/cloud tokens); what the operator configured for the app
	// is added explicitly below and kept as given (F9300).
	extra := []string{
		fmt.Sprintf("PORT=%d", port),
		fmt.Sprintf("UWAS_ASSIGNED_PORT=%d", port),
		fmt.Sprintf("UWAS_PORT_FILE=%s", portFile),
		// UWAS only ever dials 127.0.0.1 (proxy, WaitListening); an app that
		// follows HOST must not be reachable around the proxy's WAF, rate
		// limits and TLS. The operator's own HOST (p.env, added below) wins
		// when another interface is really wanted (F43300).
		"HOST=127.0.0.1",
		"NODE_ENV=production",
	}
	for k, v := range env {
		extra = append(extra, fmt.Sprintf("%s=%s", k, v))
	}
	cmd.Env = childenv.Filtered(extra...)

	logDir := filepath.Join(filepath.Dir(workDir), "logs")
	_ = osMkdirAllFn(logDir, appLogDirMode)
	if portFile != "" {
		_ = osMkdirAllFn(filepath.Dir(portFile), 0755)
		_ = os.Remove(portFile)
	}
	logFile, _ := openAppLog(filepath.Join(logDir, p.name+".log"))
	if logFile != nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}

	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return fmt.Errorf("apps: %s: start: %w", p.name, err)
	}

	m.mu.Lock()
	// If Stop() landed while this (re)start was in flight, abort: kill the
	// freshly-started process and don't register a monitor. Without this a
	// backoff-triggered restart racing with Stop() would leak a process
	// that keeps restarting, ignoring the operator's stop. The same applies
	// when Start() superseded this run while its auto-restart backoff was
	// pending: Start installs a fresh stopCh, so a channel mismatch means
	// this spawn is stale — registering it would overwrite the operator's
	// process pointer and orphan the one holding the port.
	if p.stopped || p.stopCh != expectedStopCh {
		m.mu.Unlock()
		// No monitor will wait on it: reap it here, or it stays a zombie that
		// gracefulKill also takes for a live process (F72862).
		go func() { _ = cmd.Wait() }()
		_ = gracefulKill(cmd, p.name)
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil
	}
	p.cmd = cmd
	p.startedAt = time.Now()
	stopCh := p.stopCh
	portWait := time.Minute
	if p.app != nil {
		portWait = max(portWait, time.Duration(p.app.StartupTimeout)*time.Second)
	}
	m.mu.Unlock()
	if portFile != "" {
		go m.watchPortFile(p, cmd, portFile, portWait)
	}

	if m.logger != nil {
		m.logger.Info("apps: started", "app", p.name, "pid", cmd.Process.Pid, "port", port)
	}

	// Snapshot the cmd pointer for the post-launch liveness probe
	// below. The monitor goroutine sets p.cmd = nil when the process
	// exits, so a mismatched pointer after the wait window tells us
	// the process died — without us having to compete with the monitor
	// for cmd.Wait().
	origCmd := cmd
	logPath := ""
	if logFile != nil {
		logPath = logFile.Name()
	}

	if m.logger != nil {
		m.logger.SafeGo("apps.monitor."+p.name, func() {
			m.monitorNative(p, origCmd, logFile, stopCh)
		})
	} else {
		go m.monitorNative(p, origCmd, logFile, stopCh)
	}

	// 500ms post-launch probe. Long enough for the shell to exec the
	// real binary and for trivial startup errors to manifest; short
	// enough that a healthy app's start path doesn't feel laggy. If
	// the original cmd pointer is gone, the monitor observed an early
	// exit — surface it as a failed start with the log tail attached.
	time.Sleep(500 * time.Millisecond)
	m.mu.RLock()
	exited := p.cmd != origCmd
	m.mu.RUnlock()
	if exited {
		tail := tailLogFile(logPath, 4096)
		if tail == "" {
			tail = "(no log output)"
		}
		return &exitedEarlyError{fmt.Sprintf("apps: %s: process exited within 500ms of start — startup error. Log tail:\n%s",
			p.name, tail)}
	}
	return nil
}

// tailLogFile reads up to lastN bytes from the END of a log file.
// Used by the post-launch liveness probe to attach a concrete reason
// to "started but immediately died" errors. Returns empty string on
// any error so callers can fall back to a generic message.
func tailLogFile(path string, lastN int) string {
	if path == "" || lastN <= 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	// The log is append-only and never rotated; read just the tail, not the
	// whole history, on every failed start.
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	off := fi.Size() - int64(lastN)
	if off < 0 {
		off = 0
	}
	data := make([]byte, fi.Size()-off)
	n, err := f.ReadAt(data, off)
	if err != nil && err != io.EOF {
		return ""
	}
	return strings.TrimSpace(string(data[:n]))
}

// monitorNative waits on the process and triggers auto-restart on
// crash unless stopCh fires first.
func (m *Manager) monitorNative(p *process, cmd *exec.Cmd, logFile *os.File, stopCh <-chan struct{}) {
	defer func() {
		if r := recover(); r != nil && m.logger != nil {
			m.logger.Error("apps: monitor panic", "app", p.name, "panic", r)
		}
	}()

	if cmd == nil {
		return
	}
	waitErr := cmd.Wait()
	exitedAt := time.Now()
	if logFile != nil {
		_ = logFile.Close()
	}
	select {
	case <-stopCh: // Stop is taking the whole group down itself
	default:
		// Only the shell is waited on. Children it left behind (node under a
		// killed npm) hold the port the restart needs, and once p.cmd is cleared
		// no Stop could reach them (F72859).
		killLeftoverGroup(cmd, p.name)
	}

	select {
	case <-stopCh:
		m.mu.Lock()
		if p.cmd == cmd {
			p.cmd = nil
		}
		m.mu.Unlock()
		return
	default:
	}

	m.mu.Lock()
	if p.cmd == cmd {
		p.cmd = nil
	}
	autoRestart := p.autoRestart
	crashloopGave := p.crashloopGave

	if waitErr != nil && m.logger != nil {
		m.logger.Warn("apps: process exited", "app", p.name, "error", waitErr)
	}

	if !autoRestart || crashloopGave {
		m.mu.Unlock()
		return
	}

	// Crashloop bookkeeping: an exit within crashloopHealthyWindow of
	// the previous start means we're crash-looping; escalate the
	// backoff and increment the counter. A longer uptime means the
	// app recovered, so reset.
	uptime := exitedAt.Sub(p.startedAt)
	if uptime < crashloopHealthyWindow {
		p.restartCount++
		p.lastCrashAt = exitedAt
	} else {
		p.restartCount = 0
	}

	if p.restartCount >= crashloopMaxRestarts {
		p.crashloopGave = true
		restartCount := p.restartCount
		m.mu.Unlock()
		if m.logger != nil {
			m.logger.Error("apps: giving up auto-restart after crashloop",
				"app", p.name, "consecutive_crashes", restartCount,
				"hint", "fix the underlying issue and click Start in the dashboard")
		}
		return
	}

	delay := computeBackoff(p.restartCount)
	restartCount := p.restartCount
	m.mu.Unlock()
	if m.logger != nil && restartCount > 1 {
		m.logger.Warn("apps: backing off auto-restart",
			"app", p.name, "consecutive_crashes", restartCount, "delay", delay)
	}

	m.autoRestart(p, stopCh, delay, m.startNative)
}

// exitedEarlyError is a start whose process or container ran but exited within
// the liveness probe. Its monitor is already running and owns the next restart.
type exitedEarlyError struct{ msg string }

func (e *exitedEarlyError) Error() string { return e.msg }

// autoRestart starts a crashed app again after delay. A start that fails before
// there is anything to monitor (`docker run` while dockerd restarts, a fork
// failure) counts as another crash and is retried with the same backoff and
// limit; it used to end supervision, leaving the app down with no sign that
// the supervisor had given up (F72860).
func (m *Manager) autoRestart(p *process, stopCh <-chan struct{}, delay time.Duration, start func(*process, <-chan struct{}) error) {
	for {
		backoff := time.NewTimer(delay)
		select {
		case <-stopCh:
			backoff.Stop()
			return
		case <-backoff.C:
		}
		if stopCh == nil {
			return
		}
		select {
		case <-stopCh:
			return
		default:
		}
		m.mu.Lock()
		if p.stopCh == stopCh {
			p.starting = stopCh
		}
		m.mu.Unlock()
		err := start(p, stopCh)
		m.startEnded(p, stopCh)
		if err == nil {
			return
		}
		if m.logger != nil {
			m.logger.Error("apps: auto-restart failed", "app", p.name, "error", err)
		}
		var exited *exitedEarlyError
		if errors.As(err, &exited) {
			return
		}

		m.mu.Lock()
		if p.stopped || p.stopCh != stopCh {
			m.mu.Unlock()
			return
		}
		p.restartCount++
		p.lastCrashAt = time.Now()
		restartCount := p.restartCount
		p.crashloopGave = restartCount >= crashloopMaxRestarts
		gaveUp := p.crashloopGave
		m.mu.Unlock()
		if gaveUp {
			if m.logger != nil {
				m.logger.Error("apps: giving up auto-restart after repeated failed starts",
					"app", p.name, "consecutive_failures", restartCount,
					"hint", "fix the underlying issue and click Start in the dashboard")
			}
			return
		}
		delay = computeBackoff(restartCount)
	}
}

// detectHint returns a human-readable description of what files
// detectCommand would have accepted for the given runtime. Used in
// error messages so an operator who creates a node app on an empty
// workdir sees "expected one of: server.js, index.js, app.js, or
// package.json" instead of a generic "no command" error.
func detectHint(runtimeName string) string {
	switch runtimeName {
	case "node":
		return "expected one of: server.js, index.js, app.js, or package.json in workdir"
	case "python":
		return "expected one of: manage.py, app.py, main.py, wsgi.py, or requirements.txt in workdir"
	case "ruby":
		return "expected config.ru in workdir (Rack app)"
	case "go":
		return "expected ./main binary in workdir"
	case "custom":
		return "set the command field explicitly — custom runtime has no auto-detection"
	default:
		return "set the command field explicitly, or set runtime to node/python/ruby/go for auto-detection"
	}
}

// detectCommand mirrors appmanager.detectCommand — same heuristics so
// migrating from the legacy supervisor doesn't change behavior. node
// prefers `node <entry>` over `npm start` (PORT propagation reliability).
func detectCommand(runtimeName, workDir string) string {
	switch runtimeName {
	case "node":
		if _, err := osStatFn(filepath.Join(workDir, "package.json")); err == nil {
			if cmd := detectNodePackageCommand(workDir); cmd != "" {
				return cmd
			}
		}
		for _, f := range []string{"server.js", "index.js", "app.js"} {
			if _, err := osStatFn(filepath.Join(workDir, f)); err == nil {
				return "node " + f
			}
		}
	case "python":
		if _, err := osStatFn(filepath.Join(workDir, "manage.py")); err == nil {
			return pythonCommand() + " manage.py runserver 127.0.0.1:${PORT}"
		}
		for _, f := range []string{"app.py", "main.py", "wsgi.py"} {
			if _, err := osStatFn(filepath.Join(workDir, f)); err == nil {
				return pythonCommand() + " " + f
			}
		}
		if _, err := osStatFn(filepath.Join(workDir, "requirements.txt")); err == nil {
			return "gunicorn app:app -b 127.0.0.1:${PORT}"
		}
	case "ruby":
		if _, err := osStatFn(filepath.Join(workDir, "config.ru")); err == nil {
			return "bundle exec puma -b tcp://127.0.0.1:${PORT}"
		}
	case "go":
		return "./main"
	}
	return ""
}

// pythonCommand names the installed interpreter: Debian and Ubuntu ship
// python3 without a python command (F73133).
func pythonCommand() string {
	if _, err := exec.LookPath("python"); err != nil {
		if _, err := exec.LookPath("python3"); err == nil {
			return "python3"
		}
	}
	return "python"
}

func detectNodePackageCommand(workDir string) string {
	data, err := os.ReadFile(filepath.Join(workDir, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return ""
	}
	if _, ok := pkg.Scripts["start"]; ok {
		return "npm start"
	}
	if _, ok := pkg.Scripts["preview"]; ok {
		return "npm run preview -- --host 127.0.0.1 --port ${PORT}"
	}
	return ""
}

// validateShellCommand rejects metacharacters that could chain commands
// or redirect i/o — the same allowlist used in the legacy appmanager.
// Note: ${PORT} expansion is done by string replace BEFORE this check,
// so the resulting cmdStr is plain characters.
func validateShellCommand(command string) error {
	if strings.ContainsAny(command, "\x00\n\r") {
		return fmt.Errorf("command contains forbidden control characters")
	}
	for _, f := range []string{"$(", "`", "|", ">", "<", ";", "&&", "||", "&"} {
		if strings.Contains(command, f) {
			return fmt.Errorf("command contains forbidden shell metacharacter: %q", f)
		}
	}
	return nil
}
