package cronjob

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/childenv"
)

var (
	monitorExecCommandFn = exec.Command
	monitorRuntimeGOOS   = runtime.GOOS
)

// validDomainName checks that a domain string is safe for use in filesystem paths.
// It rejects empty strings, absolute paths, path separators, traversal sequences,
// and control characters. A valid domain consists of alphanumeric chars, hyphens,
// and dots, with no leading hyphen and at least one dot.
var validDomainName = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$`)

// maxRecordedOutput caps the stdout and stderr kept per execution. Records are
// held 100 deep per job and rewritten to cron_history.json on every run, so an
// uncapped chatty command grew server memory and that file without bound.
const maxRecordedOutput = 64 << 10

// cappedBuffer keeps the first maxRecordedOutput bytes written and discards the
// rest, still reporting full writes so the command is never blocked on its pipe.
type cappedBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := maxRecordedOutput - c.buf.Len(); room < len(p) {
		c.truncated = true
		if room > 0 {
			c.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *cappedBuffer) Len() int { return c.buf.Len() }

func (c *cappedBuffer) String() string {
	if c.truncated {
		return c.buf.String() + "\n...[output truncated]"
	}
	return c.buf.String()
}

// ExecutionRecord tracks a single cron job execution.
type ExecutionRecord struct {
	ID        string        `json:"id"`
	Domain    string        `json:"domain"`
	Command   string        `json:"command"`
	Schedule  string        `json:"schedule"`
	StartedAt time.Time     `json:"started_at"`
	EndedAt   time.Time     `json:"ended_at"`
	Duration  time.Duration `json:"duration"`
	ExitCode  int           `json:"exit_code"`
	Success   bool          `json:"success"`
	Output    string        `json:"output"`
	Error     string        `json:"error,omitempty"`
}

// JobStatus represents the current status of a cron job.
type JobStatus struct {
	Domain          string            `json:"domain"`
	Command         string            `json:"command"`
	Schedule        string            `json:"schedule"`
	LastRun         *ExecutionRecord  `json:"last_run,omitempty"`
	LastSuccess     *ExecutionRecord  `json:"last_success,omitempty"`
	LastFailure     *ExecutionRecord  `json:"last_failure,omitempty"`
	SuccessCount    int               `json:"success_count"`
	FailureCount    int               `json:"failure_count"`
	ConsecutiveFail int               `json:"consecutive_fail"`
	History         []ExecutionRecord `json:"history"`
}

// Monitor tracks cron job executions and provides alerting.
type Monitor struct {
	mu         sync.RWMutex
	history    map[string][]ExecutionRecord // key: domain:command
	maxHistory int
	alertFn    func(domain, command, output string, exitCode int)
	dataDir    string
	// timeout bounds a single execution so a hung command cannot keep its
	// overlap-guard entry set forever (which would skip every future run).
	timeout time.Duration
	// Per-job overlap guard: prevents concurrent execution of the same job.
	running map[string]*runEntry // key: domain:command of the job currently running
	// rootFn resolves a domain's configured root; nil keeps the legacy guess.
	rootFn func(domain string) string
}

// runEntry is one in-flight Execute. RenameDomain re-keys it and ClearDomain
// marks it dropped, so a run that outlives a rename or a delete keeps its
// overlap guard under the job's current name and files its result there, or
// nowhere (F66800, F66801, F66802).
type runEntry struct {
	domain  string
	dropped bool
}

// defaultJobTimeout is a ceiling well above any legitimate cron job — its role
// is to reap a genuinely hung process (which would otherwise block the job
// forever via the overlap guard), not to bound normal runtimes.
const defaultJobTimeout = 24 * time.Hour

// pipeWaitDelay bounds how long Execute waits for the output pipes to close
// after the job's process has exited.
const pipeWaitDelay = time.Second

// NewMonitor creates a new cron job monitor.
func NewMonitor(dataDir string) *Monitor {
	m := &Monitor{
		history:    make(map[string][]ExecutionRecord),
		maxHistory: 100, // Keep last 100 executions per job
		dataDir:    dataDir,
		timeout:    defaultJobTimeout,
		running:    make(map[string]*runEntry),
	}
	m.loadHistory()
	return m
}

// SetRootResolver sets how Execute finds a domain's working directory. The
// resolver returns "" for a domain it does not know.
func (m *Monitor) SetRootResolver(fn func(domain string) string) {
	m.mu.Lock()
	m.rootFn = fn
	m.mu.Unlock()
}

// SetTimeout overrides the per-execution timeout. A non-positive value restores
// the default ceiling.
func (m *Monitor) SetTimeout(d time.Duration) {
	m.mu.Lock()
	if d <= 0 {
		d = defaultJobTimeout
	}
	m.timeout = d
	m.mu.Unlock()
}

// RecordExecution records a cron job execution result.
func (m *Monitor) RecordExecution(record ExecutionRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recordLocked(record)
}

// recordLocked is RecordExecution with m.mu held.
func (m *Monitor) recordLocked(record ExecutionRecord) {
	key := m.jobKey(record.Domain, record.Command)
	m.history[key] = append(m.history[key], record)

	// Trim history if too large
	if len(m.history[key]) > m.maxHistory {
		m.history[key] = m.history[key][len(m.history[key])-m.maxHistory:]
	}

	// Persist to disk
	m.saveHistory()
}

// Execute runs a cron job and records the result.
// If the job is already running (overlap), it returns immediately with an error.
func (m *Monitor) Execute(domain, schedule, command string) ExecutionRecord {
	key := m.jobKey(domain, command)

	// Overlap guard: skip if already running
	m.mu.Lock()
	if m.running[key] != nil {
		m.mu.Unlock()
		return ExecutionRecord{
			ID:       fmt.Sprintf("%d", time.Now().UnixNano()),
			Domain:   domain,
			Command:  command,
			Schedule: schedule,
			Success:  false,
			Error:    "skipped: job already running",
		}
	}
	run := &runEntry{domain: domain}
	m.running[key] = run
	m.mu.Unlock()

	// Ensure we mark the job as not running when done, under the name the job
	// has now (a rename may have re-keyed the guard).
	defer func() {
		m.mu.Lock()
		if k := m.jobKey(run.domain, command); m.running[k] == run {
			delete(m.running, k)
		}
		m.mu.Unlock()
	}()

	record := ExecutionRecord{
		ID:        fmt.Sprintf("%d", time.Now().UnixNano()),
		Domain:    domain,
		Command:   command,
		Schedule:  schedule,
		StartedAt: time.Now(),
	}

	// Execute the command
	if err := ValidateShellCommand(command); err != nil {
		record.EndedAt = time.Now()
		record.Duration = record.EndedAt.Sub(record.StartedAt)
		record.Success = false
		record.Error = fmt.Sprintf("invalid command: %v", err)
		m.finishRun(run, &record)
		return record
	}

	var cmd *exec.Cmd
	if monitorRuntimeGOOS == "windows" {
		cmd = monitorExecCommandFn("cmd", "/c", command)
	} else {
		cmd = monitorExecCommandFn("sh", "-c", command)
	}

	// The command's output is returned to the caller and to alert channels; keep
	// UWAS's own secrets out of its environment (F56002).
	if cmd.Env == nil {
		cmd.Env = childenv.Filtered()
	}

	// Set working directory to domain root if possible.
	// domain is validated by the HTTP handler's JSON schema; additionally
	// check here to prevent path traversal even if domain escapes validation.
	m.mu.RLock()
	rootFn := m.rootFn
	m.mu.RUnlock()
	if rootFn != nil && domain != "" {
		if root := rootFn(domain); root != "" {
			if info, err := os.Stat(root); err == nil && info.IsDir() {
				cmd.Dir = root
			}
		}
	}
	if cmd.Dir == "" && domain != "" && m.dataDir != "" && validDomainName.MatchString(domain) {
		domainRoot := filepath.Join(m.dataDir, "..", "domains", domain)
		if info, err := os.Stat(domainRoot); err == nil && info.IsDir() {
			cmd.Dir = domainRoot
		}
	}

	stdout, stderr := &cappedBuffer{}, &cappedBuffer{}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	m.mu.RLock()
	timeout := m.timeout
	m.mu.RUnlock()
	if timeout <= 0 {
		timeout = defaultJobTimeout
	}
	err := runWithTimeout(cmd, timeout)
	record.EndedAt = time.Now()
	record.Duration = record.EndedAt.Sub(record.StartedAt)

	if cmd.ProcessState != nil {
		record.ExitCode = cmd.ProcessState.ExitCode()
	}

	record.Output = stdout.String()
	if stderr.Len() > 0 {
		record.Error = stderr.String()
	}

	if err != nil {
		record.Success = false
		record.Error = err.Error()
		if stderr.Len() > 0 {
			record.Error += ": " + stderr.String()
		}
	} else {
		record.Success = true
	}

	m.finishRun(run, &record)

	// Trigger alert on failure
	m.mu.RLock()
	alertFn := m.alertFn
	m.mu.RUnlock()
	if !record.Success && alertFn != nil {
		alertFn(record.Domain, command, record.Output+record.Error, record.ExitCode)
	}

	return record
}

// finishRun files a finished run's record under the job's current domain, or
// not at all when the domain was cleared while it ran.
func (m *Monitor) finishRun(run *runEntry, record *ExecutionRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record.Domain = run.domain
	if !run.dropped {
		m.recordLocked(*record)
	}
}

// GetStatus returns the current status for a specific job.
func (m *Monitor) GetStatus(domain, command string) *JobStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := m.jobKey(domain, command)
	history := m.history[key]
	if len(history) == 0 {
		return nil
	}

	status := &JobStatus{
		Domain:   domain,
		Command:  command,
		Schedule: history[len(history)-1].Schedule,
		History:  make([]ExecutionRecord, len(history)),
	}
	copy(status.History, history)

	// Calculate stats
	for i := len(history) - 1; i >= 0; i-- {
		rec := history[i]
		if status.LastRun == nil {
			status.LastRun = &rec
		}
		if rec.Success {
			status.SuccessCount++
			if status.LastSuccess == nil {
				status.LastSuccess = &rec
			}
		} else {
			status.FailureCount++
			if status.LastFailure == nil {
				status.LastFailure = &rec
			}
			// Consecutive failures only count from the newest run backwards
			// until the first success — a failure older than a success is not
			// part of the current failure streak.
			if status.LastSuccess == nil {
				status.ConsecutiveFail++
			}
		}
	}

	return status
}

// GetAllStatus returns status for all jobs.
func (m *Monitor) GetAllStatus() []JobStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var statuses []JobStatus
	for key, history := range m.history {
		domain, command, ok := splitJobKey(key, history)
		if !ok {
			continue
		}
		if status := m.getStatusUnsafe(domain, command); status != nil {
			statuses = append(statuses, *status)
		}
	}
	sortStatuses(statuses)
	return statuses
}

// ValidateShellCommand rejects commands with dangerous shell metacharacters.
// Exported for reuse by internal/apps.
func ValidateShellCommand(command string) error {
	if strings.ContainsAny(command, "\x00\n\r") {
		return fmt.Errorf("command contains forbidden control characters")
	}
	forbidden := []string{"$(", "`", "|", ">", "<", ";", "&&", "||", "&"}
	for _, f := range forbidden {
		if strings.Contains(command, f) {
			return fmt.Errorf("command contains forbidden shell metacharacter: %q", f)
		}
	}
	return nil
}

// validateShellCommand is the unexported alias used by existing tests.
func validateShellCommand(command string) error { return ValidateShellCommand(command) }

// GetDomainStatus returns all job statuses for a domain.
func (m *Monitor) GetDomainStatus(domain string) []JobStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var statuses []JobStatus
	for key, history := range m.history {
		owner, command, ok := splitJobKey(key, history)
		if !ok || owner != domain || len(history) == 0 {
			continue
		}
		if status := m.getStatusUnsafe(domain, command); status != nil {
			statuses = append(statuses, *status)
		}
	}
	sortStatuses(statuses)
	return statuses
}

// sortStatuses puts jobs in a fixed order; the history map has none, so the
// panel's rows changed places on every refresh (F73227).
func sortStatuses(statuses []JobStatus) {
	slices.SortFunc(statuses, func(a, b JobStatus) int {
		return cmp.Or(strings.Compare(a.Domain, b.Domain), strings.Compare(a.Command, b.Command))
	})
}

func (m *Monitor) getStatusUnsafe(domain, command string) *JobStatus {
	key := m.jobKey(domain, command)
	history := m.history[key]
	if len(history) == 0 {
		return nil
	}

	status := &JobStatus{
		Domain:   domain,
		Command:  command,
		Schedule: history[len(history)-1].Schedule,
		History:  make([]ExecutionRecord, 0, 10), // Last 10 for summary
	}

	// Only include last 10 in the summary
	start := 0
	if len(history) > 10 {
		start = len(history) - 10
	}
	for i := start; i < len(history); i++ {
		status.History = append(status.History, history[i])
	}

	// Calculate stats from full history
	for i := len(history) - 1; i >= 0; i-- {
		rec := history[i]
		if status.LastRun == nil {
			status.LastRun = &rec
		}
		if rec.Success {
			status.SuccessCount++
			if status.LastSuccess == nil {
				status.LastSuccess = &rec
			}
		} else {
			status.FailureCount++
			if status.LastFailure == nil {
				status.LastFailure = &rec
			}
			// Consecutive failures only count from the newest run backwards
			// until the first success — a failure older than a success is not
			// part of the current failure streak.
			if status.LastSuccess == nil {
				status.ConsecutiveFail++
			}
		}
	}

	return status
}

// SetAlertFunc sets the alert callback for failed jobs.
func (m *Monitor) SetAlertFunc(fn func(domain, command, output string, exitCode int)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alertFn = fn
}

// ClearHistory clears execution history for a job.
func (m *Monitor) ClearHistory(domain, command string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.jobKey(domain, command)
	delete(m.history, key)
	m.saveHistory()
}

// ClearDomain drops the execution history of every job of a domain. History is
// kept per domain:command for the life of the process and rewritten whole to
// cron_history.json on every run, so nothing else ever releases it, and a
// hostname handed to the next tenant would inherit the previous tenant's
// captured job output and failure streak (F53603).
func (m *Monitor) ClearDomain(domain string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, run := range m.running {
		if run.domain == domain {
			run.dropped = true
		}
	}
	changed := false
	for key, history := range m.history {
		if owner, _, ok := splitJobKey(key, history); ok && owner == domain {
			delete(m.history, key)
			changed = true
		}
	}
	if changed {
		m.saveHistory()
	}
}

// RenameDomain moves the execution history of every job of oldDomain to
// newDomain, so it follows the jobs RenameDomain (manager) re-labels and is
// released by ClearDomain(newDomain) when the renamed domain goes (F65401).
func (m *Monitor) RenameDomain(oldDomain, newDomain string) {
	if oldDomain == newDomain {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	prefix := oldDomain + ":"
	for key, run := range m.running {
		if run.domain != oldDomain {
			continue
		}
		delete(m.running, key)
		run.domain = newDomain
		if newKey := m.jobKey(newDomain, strings.TrimPrefix(key, prefix)); m.running[newKey] == nil {
			m.running[newKey] = run
		}
	}
	var keys []string
	for key, history := range m.history {
		if owner, _, ok := splitJobKey(key, history); ok && owner == oldDomain {
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		records := make([]ExecutionRecord, len(m.history[key]))
		copy(records, m.history[key])
		for i := range records {
			records[i].Domain = newDomain
		}
		m.history[m.jobKey(newDomain, strings.TrimPrefix(key, prefix))] = records
		delete(m.history, key)
	}
	if len(keys) > 0 {
		m.saveHistory()
	}
}

// runWithTimeout runs cmd and kills it if it exceeds timeout, so a hung command
// cannot block the job's overlap guard indefinitely. It kills the whole process
// group (setProcessGroup runs the command in its own group) — killing only the
// shell would leave a forked child holding the stdout pipe, and cmd.Wait would
// then block until that child exited anyway. The process is reaped after the
// kill to avoid a zombie.
func runWithTimeout(cmd *exec.Cmd, timeout time.Duration) error {
	setProcessGroup(cmd)
	// A descendant that left the process group (setsid, a daemonizing
	// command) keeps the output pipes open past the job and past the group
	// kill; without WaitDelay, Wait would block until it exits and the
	// overlap guard would stay set (F1690).
	cmd.WaitDelay = pipeWaitDelay
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		// The job itself succeeded; only a leftover descendant held the pipes.
		if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
			err = nil
		}
		done <- err
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		killProcessGroup(cmd)
		<-done // reap the killed process
		return fmt.Errorf("command timed out after %s", timeout)
	}
}

func (m *Monitor) jobKey(domain, command string) string {
	return domain + ":" + command
}

// splitJobKey returns the domain and command a history key stands for. The
// records name the domain: the key alone is ambiguous, because the domain may
// carry a port ("shop.example:8443") and the command may contain colons
// (F72963). A key without such a record is cut at its first colon.
func splitJobKey(key string, history []ExecutionRecord) (domain, command string, ok bool) {
	if n := len(history); n > 0 && history[n-1].Domain != "" {
		if command, ok = strings.CutPrefix(key, history[n-1].Domain+":"); ok {
			return history[n-1].Domain, command, true
		}
	}
	return strings.Cut(key, ":")
}

func (m *Monitor) historyFile() string {
	if m.dataDir == "" {
		return ""
	}
	return filepath.Join(m.dataDir, "cron_history.json")
}

func (m *Monitor) loadHistory() {
	file := m.historyFile()
	if file == "" {
		return
	}

	data, err := os.ReadFile(file)
	if err != nil {
		return
	}

	var history map[string][]ExecutionRecord
	if err := json.Unmarshal(data, &history); err != nil {
		return
	}

	// A history file containing literal `null` unmarshals to a nil map. Assigning
	// it would make the next RecordExecution write to a nil map and panic, so
	// keep the initialized map when the file has no usable content.
	if history == nil {
		return
	}
	m.history = history
}

func (m *Monitor) saveHistory() {
	file := m.historyFile()
	if file == "" {
		return
	}

	// Ensure directory exists
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return
	}

	data, err := json.Marshal(m.history)
	if err != nil {
		slog.Warn("cronjob: failed to marshal history", "file", file, "error", err)
		return
	}
	// The history holds every job's captured output and lives in the shared
	// web root, so it is written owner-only; a temp file + rename also keeps
	// an older 0644 file from lingering and never leaves a torn file.
	tmp, err := os.CreateTemp(dir, "cron_history.json.tmp-*")
	if err != nil {
		slog.Warn("cronjob: failed to write history", "file", file, "error", err)
		return
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr == nil && cerr == nil {
		werr = os.Rename(tmp.Name(), file)
	} else if werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(tmp.Name())
		slog.Warn("cronjob: failed to write history", "file", file, "error", werr)
	}
}

// WrapCommand wraps a cron command to be monitored.
// This should be used when setting up the crontab entry.
func (m *Monitor) WrapCommand(domain, schedule, command string) string {
	payload, _ := json.Marshal(struct {
		Domain   string `json:"domain"`
		Schedule string `json:"schedule"`
		Command  string `json:"command"`
	}{
		Domain:   domain,
		Schedule: schedule,
		Command:  command,
	})
	quotedPayload := "'" + strings.ReplaceAll(string(payload), "'", "'\\''") + "'"
	// Create a wrapper that calls the UWAS cron executor
	// The wrapper will record execution via the API
	return fmt.Sprintf("curl -s -X POST http://localhost:8080/api/v1/cron/execute \\\n  -H 'Content-Type: application/json' \\\n  -d %s 2>&1 || %s",
		quotedPayload, command)
}
