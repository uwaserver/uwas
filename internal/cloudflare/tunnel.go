package cloudflare

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// Runner manages the lifecycle of `cloudflared tunnel run` processes (token via TUNNEL_TOKEN).
// One Runner is shared by the admin server.
type Runner struct {
	mu     sync.Mutex
	procs  map[string]*runningProc // tunnelID → process
	logger *logger.Logger
	binary string // "" → resolved at run time via PATH
}

type runningProc struct {
	tunnelID  string
	cmd       *exec.Cmd
	startedAt time.Time
	stopCh    chan struct{}
	stopped   bool // set once by Stop; guards close(stopCh) and aborts in-flight restarts
	logTail   *ringBuffer
}

// NewRunner returns a Runner that uses cloudflared from PATH.
func NewRunner(log *logger.Logger) *Runner {
	return &Runner{
		procs:  make(map[string]*runningProc),
		logger: log,
	}
}

// IsRunning reports whether the tunnel currently has a live process.
func (r *Runner) IsRunning(tunnelID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.procs[tunnelID]
	return ok && p.cmd != nil && p.cmd.Process != nil
}

// Status describes one running tunnel for the dashboard.
type Status struct {
	TunnelID  string    `json:"tunnel_id"`
	Running   bool      `json:"running"`
	PID       int       `json:"pid,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	Uptime    string    `json:"uptime,omitempty"`
}

// StatusOf returns whether the tunnel is up and basic process info.
func (r *Runner) StatusOf(tunnelID string) Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.procs[tunnelID]
	if !ok || p.cmd == nil || p.cmd.Process == nil {
		return Status{TunnelID: tunnelID, Running: false}
	}
	return Status{
		TunnelID:  tunnelID,
		Running:   true,
		PID:       p.cmd.Process.Pid,
		StartedAt: p.startedAt,
		Uptime:    formatUptime(time.Since(p.startedAt)),
	}
}

// Tail returns the last N lines from the tunnel's combined stdout/stderr buffer.
func (r *Runner) Tail(tunnelID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.procs[tunnelID]
	if !ok || p.logTail == nil {
		return ""
	}
	return p.logTail.String()
}

// Start spawns `cloudflared tunnel run` (TUNNEL_TOKEN=<token>) and registers a monitor
// that auto-restarts on crash (up to ~ once every 2s).
func (r *Runner) Start(tunnelID, token string) error {
	if token == "" {
		return fmt.Errorf("connector token is empty")
	}
	r.mu.Lock()
	// Reject if the tunnel is already managed and not stopped. Checking
	// `cmd != nil` instead left a race window: between storing the placeholder
	// below (cmd still nil) and spawn() assigning cmd — and during a monitor
	// restart backoff (cmd temporarily nil) — a second Start saw cmd==nil,
	// proceeded, and leaked an untracked second cloudflared process. A
	// non-stopped entry means "running or starting"; Stop() sets stopped=true so
	// a genuine restart is still allowed.
	if existing, ok := r.procs[tunnelID]; ok && !existing.stopped {
		pid := 0
		if existing.cmd != nil && existing.cmd.Process != nil {
			pid = existing.cmd.Process.Pid
		}
		r.mu.Unlock()
		return fmt.Errorf("tunnel %s already running or starting (pid %d)", tunnelID, pid)
	}
	p := &runningProc{
		tunnelID: tunnelID,
		stopCh:   make(chan struct{}),
		logTail:  newRingBuffer(64), // last 64 log lines
	}
	r.procs[tunnelID] = p
	r.mu.Unlock()

	if err := r.spawn(p, token); err != nil {
		// Remove the placeholder so a later Start can retry. Leaving a
		// non-stopped entry (missing binary, pipe error, cmd.Start failure)
		// made every subsequent Start fail with "already running or starting
		// (pid 0)" until process restart.
		r.mu.Lock()
		if cur, ok := r.procs[tunnelID]; ok && cur == p {
			delete(r.procs, tunnelID)
		}
		r.mu.Unlock()
		return err
	}
	return nil
}

// spawn launches the process and starts the monitor goroutine.
func (r *Runner) spawn(p *runningProc, token string) error {
	binary := r.binary
	if binary == "" {
		bin, err := exec.LookPath("cloudflared")
		if err != nil {
			return fmt.Errorf("cloudflared binary not found on PATH: %w", err)
		}
		binary = bin
	}

	// Pass the connector token via TUNNEL_TOKEN (cloudflared's env binding
	// for --token), not argv: /proc/<pid>/cmdline is world-readable, so any
	// local user (e.g. a site's PHP-FPM pool) could read it and hijack the
	// tunnel. /proc/<pid>/environ is owner-only.
	cmd := execCommandFn(binary, "tunnel", "--no-autoupdate", "run")
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, "TUNNEL_TOKEN="+token)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start cloudflared: %w", err)
	}

	r.mu.Lock()
	// Assign cmd before checking p.stopped so that Stop() racing at this point
	// always sees a non-nil p.cmd and can kill the newly-started process.
	// If Stop() lands earlier (before cmd.Start), p.cmd stays nil and Stop()
	// kills it directly via cmd.Process.Kill() — cmd is still accessible on the
	// stack of the spawn goroutine that called Start().
	p.cmd = cmd
	// If Stop() landed while this (re)start was in flight, abort: kill the
	// freshly-started process and do not register a monitor. Without this check
	// a backoff-triggered restart racing with Stop() would leak a process that
	// keeps restarting forever, ignoring the operator's stop.
	if p.stopped {
		// No monitor will run for this process, so clear p.cmd (else
		// IsRunning/StatusOf report the killed process as live) and reap it
		// here (else it stays a zombie and its stdout/stderr pipes leak).
		p.cmd = nil
		r.mu.Unlock()
		if killErr := cmd.Process.Kill(); killErr != nil && r.logger != nil {
			r.logger.Warn("cloudflared: failed to kill process on stop race",
				"tunnel_id", p.tunnelID, "pid", cmd.Process.Pid, "error", killErr)
		}
		_ = cmd.Wait()
		return nil
	}
	p.startedAt = time.Now()
	// Snapshot the stop channel under the lock. p.stopCh is fixed for the proc's
	// lifetime (Stop() closes it but never replaces it), so the monitor always
	// watches the exact channel Stop() will close — no missed-close race.
	stopCh := p.stopCh
	r.mu.Unlock()

	if r.logger != nil {
		r.logger.Info("cloudflared started", "tunnel_id", p.tunnelID, "pid", cmd.Process.Pid)
	}

	// Drain output into ring buffer (and to logger as Debug).
	var drained sync.WaitGroup
	drained.Add(2)
	go func() { defer drained.Done(); drainOutput(stdout, p.logTail) }()
	go func() { defer drained.Done(); drainOutput(stderr, p.logTail) }()

	// Monitor process — auto-restart on unclean exit unless Stop() was called.
	go r.monitor(p, token, cmd, stopCh, &drained)
	return nil
}

// monitor waits for the run to end. drained, when set, completes once both
// output drains have read to EOF.
func (r *Runner) monitor(p *runningProc, token string, cmd *exec.Cmd, stopCh chan struct{}, drained *sync.WaitGroup) {
	defer func() {
		if rec := recover(); rec != nil && r.logger != nil {
			r.logger.Error("cloudflared monitor panic", "tunnel_id", p.tunnelID, "panic", rec)
		}
	}()
	if cmd == nil {
		return
	}
	// Wait closes the stdout/stderr pipes, dropping whatever cloudflared wrote
	// that was not read yet — typically its final error line, the reason it
	// exited, which is what the dashboard's log tail is for (F69700).
	if drained != nil {
		drained.Wait()
	}
	waitErr := cmd.Wait()

	select {
	case <-stopCh:
		// Graceful stop requested.
		r.mu.Lock()
		p.cmd = nil
		r.mu.Unlock()
		return
	default:
	}

	r.mu.Lock()
	p.cmd = nil
	r.mu.Unlock()
	if r.logger != nil {
		r.logger.Warn("cloudflared exited unexpectedly", "tunnel_id", p.tunnelID, "error", errString(waitErr))
	}
	// ...

	// Backoff before restart, allowing Stop() to break out.
	backoff := time.NewTimer(2 * time.Second)
	select {
	case <-stopCh:
		backoff.Stop()
		return
	case <-backoff.C:
	}
	if err := r.spawn(p, token); err != nil {
		if r.logger != nil {
			r.logger.Error("cloudflared restart failed", "tunnel_id", p.tunnelID, "error", err.Error())
		}
		// Drop the dead entry so a manual Start can retry — same stuck-state
		// hazard as a failed initial spawn.
		r.mu.Lock()
		if cur, ok := r.procs[p.tunnelID]; ok && cur == p {
			delete(r.procs, p.tunnelID)
		}
		r.mu.Unlock()
	}
}

// Stop kills the cloudflared process for a tunnel and prevents auto-restart.
// Returns nil if the tunnel was not running.
func (r *Runner) Stop(tunnelID string) error {
	r.mu.Lock()
	p, ok := r.procs[tunnelID]
	if !ok {
		r.mu.Unlock()
		return nil
	}
	// Idempotent: close stopCh exactly once. Start() always allocates a fresh
	// runningProc (with a fresh stopCh), so there is no need to replace the
	// channel here — and replacing it would race with an in-flight restart's
	// snapshot, losing the stop signal.
	if !p.stopped {
		p.stopped = true
		close(p.stopCh)
	}
	// Capture cmd while holding the lock so monitor() cannot nil it between
	// this read and the nil-check below. After p.stopped is set, monitor()
	// will not restart a nil cmd, so the pointer remains stable after unlock.
	cmd := p.cmd
	r.mu.Unlock()

	// A process that already exited on its own is the outcome Stop wants —
	// Kill returns os.ErrProcessDone in that case, which is not a failure.
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("kill cloudflared: %w", err)
	}
	return nil
}

// StopAll stops every tracked cloudflared process and prevents their
// auto-restart. Called on shutdown so connectors do not outlive uwas as
// untracked orphans that keep forwarding traffic.
func (r *Runner) StopAll() error {
	r.mu.Lock()
	ids := make([]string, 0, len(r.procs))
	for id := range r.procs {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	var errs []error
	for _, id := range ids {
		if err := r.Stop(id); err != nil {
			errs = append(errs, fmt.Errorf("tunnel %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// Forget removes a tunnel from the runner's tracking (after a Delete).
func (r *Runner) Forget(tunnelID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.procs, tunnelID)
}

// --- helpers ---

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func formatUptime(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh%dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm%ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func drainOutput(rc io.ReadCloser, ring *ringBuffer) {
	defer rc.Close()
	buf := make([]byte, 4096)
	for {
		n, err := rc.Read(buf)
		if n > 0 && ring != nil {
			ring.Write(buf[:n])
		}
		if err != nil {
			return
		}
	}
}
