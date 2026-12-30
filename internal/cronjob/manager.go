// Package cronjob manages per-domain cron jobs.
package cronjob

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	execCommandFn = exec.Command
	runtimeGOOS   = runtime.GOOS

	// crontabTimeout bounds every crontab invocation.
	//
	// These run inside an admin HTTP handler and had no deadline. crontab can
	// block — waiting on a lock, on a filesystem that is not answering, or on
	// a host where installing a crontab needs a permission the process does
	// not have — and a blocked call held the request open with nothing to
	// interrupt it. It also hung the test suite for the full 10 minute
	// package timeout on any machine where that happens.
	crontabTimeout = 10 * time.Second
)

// runCrontab runs a crontab invocation with a deadline, killing it if it
// overruns. It reports the timeout as an error rather than waiting.
//
// Start is called on this goroutine on purpose. Running cmd.Run in a
// goroutine and reaching for cmd.Process from here races: Run sets Process
// while this side reads it. After Start returns, Process is set and stable,
// and killing it while Wait runs is the documented pattern.
//
// stderr is captured and attached to an ExitError the way cmd.Output does,
// because readCrontab tells "no crontab for user" — an empty crontab, not a
// failure — from a real error by reading it.
func runCrontab(cmd *exec.Cmd, capture bool) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	if capture {
		cmd.Stdout = &stdout
	}
	if cmd.Stderr == nil {
		cmd.Stderr = &stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(crontabTimeout)
	defer timer.Stop()

	select {
	case err := <-done:
		select { case <-timer.C: default: }
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) == 0 {
			ee.Stderr = stderr.Bytes()
		}
		return stdout.Bytes(), err
	case <-timer.C:
		_ = cmd.Process.Kill()
		<-done // reap the killed process
		return nil, fmt.Errorf("crontab did not respond within %s", crontabTimeout)
	}
}

// Job represents a cron job entry.
type Job struct {
	Schedule string `json:"schedule"` // cron expression: "*/5 * * * *"
	Command  string `json:"command"`
	Domain   string `json:"domain,omitempty"`
	Comment  string `json:"comment,omitempty"`
}

const uwasMarker = "# UWAS managed"

// crontabMu serializes the read-modify-write in Add, Remove and
// RemoveByDomain. Without it two concurrent admin calls read the same crontab
// and the second write silently drops the first one's change.
var crontabMu sync.Mutex

func lockCrontab() func() {
	crontabMu.Lock()
	return crontabMu.Unlock
}

// cronFieldRe is one field of a 5-field schedule: numbers, names (mon, jan),
// and the * , / - operators. Anything else — spaces, shell metacharacters —
// would end up in the command part of the crontab line.
var cronFieldRe = regexp.MustCompile(`^[0-9A-Za-z*,/-]+$`)

var cronShorthands = map[string]bool{
	"@reboot": true, "@yearly": true, "@annually": true, "@monthly": true,
	"@weekly": true, "@daily": true, "@midnight": true, "@hourly": true,
}

// validateSchedule rejects a schedule that is not exactly five cron fields or
// one @shorthand. cron treats everything after the fifth field as the
// command, so an unchecked Schedule bypasses ValidateShellCommand.
func validateSchedule(schedule string) error {
	fields := strings.Fields(schedule)
	if len(fields) == 1 && cronShorthands[fields[0]] {
		return nil
	}
	if len(fields) != 5 {
		return fmt.Errorf("invalid cron schedule %q: want 5 fields or an @shorthand", schedule)
	}
	for _, f := range fields {
		if !cronFieldRe.MatchString(f) {
			return fmt.Errorf("invalid cron schedule field %q", f)
		}
	}
	return nil
}

// normalizeSchedule joins the schedule fields with single spaces, the form
// parseCronLine reports.
func normalizeSchedule(schedule string) string {
	return strings.Join(strings.Fields(schedule), " ")
}

// readCrontab returns the user's current crontab. A genuinely empty crontab
// (`crontab -l` exits non-zero with a "no crontab for ..." message) is reported
// as ("", nil). Any other failure returns an error so write callers ABORT
// instead of treating a transient `crontab -l` failure as "no jobs" and then
// overwriting an existing crontab with only their own entry — which would
// destroy every unrelated cron job on the system.
func readCrontab() (string, error) {
	out, err := runCrontab(execCommandFn("crontab", "-l"), true)
	if err == nil {
		return string(out), nil
	}
	var stderr string
	if ee, ok := err.(*exec.ExitError); ok {
		stderr = string(ee.Stderr)
	}
	if strings.Contains(strings.ToLower(stderr), "no crontab") {
		return "", nil
	}
	return "", fmt.Errorf("read crontab: %w: %s", err, strings.TrimSpace(stderr))
}

// isJobLine reports whether line can be the job line that follows a marker.
// Add always writes the job directly under its marker; a comment or blank line
// there means the marker is orphaned (the operator removed the job by hand),
// and that line belongs to something else — often the next job's marker.
func isJobLine(line string) bool {
	line = strings.TrimSpace(line)
	// Any schedule counts, also one edited by hand to a form validateSchedule
	// refuses ("0~30 2 * * *"): the job still belongs to its marker (F73852).
	return line != "" && !strings.HasPrefix(line, "#") && !cronEnvRe.MatchString(line)
}

// cronEnvRe is a variable assignment (MAILTO=…, PATH = …). A job line starts
// with a minute or an @shorthand, never with a name.
var cronEnvRe = regexp.MustCompile(`^["']?[A-Za-z_][A-Za-z0-9_]*["']?\s*=`)

// isManagedMarker matches the complete marker token, not another comment
// whose word merely starts with it (for example "managed-by-operator").
func isManagedMarker(line string) bool {
	line = strings.TrimSpace(line)
	return line == uwasMarker || strings.HasPrefix(line, uwasMarker+" ") ||
		strings.HasPrefix(line, uwasMarker+"\t")
}

// List returns all UWAS-managed cron jobs.
func List() ([]Job, error) {
	if runtimeGOOS == "windows" {
		return nil, nil
	}
	// Route through readCrontab so a failed `crontab -l` is reported instead of
	// being read as "no jobs". A genuinely empty crontab still yields ("", nil);
	// every other failure (timeout, lock contention, permission) now surfaces
	// as an error, which is the case the admin API's 500 branch already expects.
	existing, err := readCrontab()
	if err != nil {
		return nil, err
	}

	var jobs []Job
	lines := strings.Split(existing, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		// The marker is only a job marker at the start of a line (Add always
		// writes it there). A comment elsewhere that QUOTES the marker text
		// — "restored from backup (was # UWAS managed …)" — must not turn the
		// following line, often an operator's own cron entry, into a phantom
		// managed job here and in Remove (same rule as RemoveByDomain).
		if !isManagedMarker(line) {
			continue
		}
		// Next line is the actual job
		if i+1 < len(lines) && isJobLine(lines[i+1]) {
			job := parseCronLine(lines[i+1])
			// The marker line is "# UWAS managed [domain] comment", as Add
			// writes it. Split the bracketed domain from the comment.
			rest := strings.TrimSpace(strings.TrimPrefix(line, uwasMarker))
			if strings.HasPrefix(rest, "[") {
				if end := strings.Index(rest, "]"); end >= 0 {
					job.Domain = rest[1:end]
					rest = strings.TrimSpace(rest[end+1:])
				}
			}
			job.Comment = rest
			jobs = append(jobs, job)
		}
	}
	return jobs, nil
}

// ErrInvalidJob matches (errors.Is) every rejection Add makes before touching
// the crontab: the caller's job is malformed, nothing on the host failed.
var ErrInvalidJob = errors.New("invalid cron job")

type invalidJobError struct{ error }

func (invalidJobError) Is(target error) bool { return target == ErrInvalidJob }
func (e invalidJobError) Unwrap() error      { return e.error }

// validateJob checks and normalizes a job in place.
func validateJob(job *Job) error {
	// Reject newlines/carriage returns to prevent crontab injection.
	if strings.ContainsAny(job.Schedule, "\n\r") || strings.ContainsAny(job.Command, "\n\r") ||
		strings.ContainsAny(job.Domain, "\n\r") || strings.ContainsAny(job.Comment, "\n\r") {
		return fmt.Errorf("cron fields must not contain newlines")
	}
	// Enforce the same shell metacharacter restriction that Monitor.Execute
	// applies at execution time. Without this, a malicious admin can inject
	// cron jobs with $(...), `...`, |, >, ;, etc., and those commands will
	// execute when cron fires — bypassing the per-execution validation.
	if err := ValidateShellCommand(job.Command); err != nil {
		return err
	}
	if err := validateSchedule(job.Schedule); err != nil {
		return err
	}
	// parseCronLine reads the crontab back with the schedule fields joined by
	// single spaces and the command trimmed, so store that spelling: otherwise
	// the dedup below and Remove never match what was written.
	job.Schedule = normalizeSchedule(job.Schedule)
	job.Command = strings.TrimSpace(job.Command)
	// cron turns every unescaped % into a newline and feeds the rest to stdin,
	// so % is written escaped (below). A literal `\%` can't be expressed:
	// escaping gives `\\%`, which cron reads as a backslash and then a terminating %.
	if strings.Contains(job.Command, `\%`) {
		return fmt.Errorf(`command must not contain "\%%"`)
	}
	return nil
}

// Add adds a cron job.
func Add(job Job) error {
	if runtimeGOOS == "windows" {
		return fmt.Errorf("cron not supported on Windows")
	}
	if err := validateJob(&job); err != nil {
		return invalidJobError{err}
	}

	defer lockCrontab()()
	existing, err := readCrontab()
	if err != nil {
		return err
	}
	// Prevent duplicate entries: if a job with the same schedule and command
	// already exists in the crontab, skip the write. Without this, two calls
	// to Add() with identical schedule+command would write two crontab lines,
	// and cron would fire both on every matching tick — doubling side-effects.
	// The Monitor.Execute overlap guard only prevents concurrent calls from the
	// same goroutine, not two crontab entries from firing simultaneously.
	for _, line := range strings.Split(existing, "\n") {
		// A marker quoted inside a command is still part of an actual job.
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		parsed := parseCronLine(line)
		if parsed.Schedule == job.Schedule && parsed.Command == job.Command {
			return fmt.Errorf("cron job already exists: schedule=%s command=%s", job.Schedule, job.Command)
		}
	}
	comment := fmt.Sprintf("%s [%s] %s", uwasMarker, job.Domain, job.Comment)
	entry := fmt.Sprintf("%s\n%s %s\n", comment, job.Schedule, strings.ReplaceAll(job.Command, "%", `\%`))

	if existing != "" && !strings.HasSuffix(existing, "\n") {
		existing += "\n"
	}
	newCrontab := existing + entry
	err = writeCrontab(newCrontab)
	// The rest of the file is what crontab accepted before, so a syntax error
	// is the new job's: a value validateSchedule does not check (F73072).
	if err != nil && strings.Contains(err.Error(), "errors in crontab file") {
		return invalidJobError{err}
	}
	return err
}

// ErrJobNotFound is returned by Remove when no managed job matches.
var ErrJobNotFound = errors.New("cron job not found; it may already be deleted or changed")

// Remove removes a cron job by matching schedule + command.
func Remove(schedule, command string) error {
	if runtimeGOOS == "windows" {
		return fmt.Errorf("cron not supported on Windows")
	}

	schedule, command = normalizeSchedule(schedule), strings.TrimSpace(command)
	defer lockCrontab()()
	existing, err := readCrontab()
	if err != nil {
		return err
	}
	lines := strings.Split(existing, "\n")
	var filtered []string

	for i := 0; i < len(lines); i++ {
		// A UWAS job is a marker comment line followed by its job line. Only
		// remove the pair whose job line actually matches schedule+command —
		// previously the marker caused the next line to be dropped
		// unconditionally, deleting EVERY UWAS-managed cron job. The marker
		// only counts at the start of the line, as in List and
		// RemoveByDomain: a comment elsewhere that merely quotes the marker
		// text must not hand us the operator's own cron line behind it.
		if isManagedMarker(lines[i]) && i+1 < len(lines) {
			j := parseCronLine(lines[i+1])
			if j.Schedule == schedule && j.Command == command {
				i++ // skip both the comment and the matching job line
				continue
			}
		}
		filtered = append(filtered, lines[i])
	}

	if len(filtered) == len(lines) {
		return ErrJobNotFound
	}
	return writeCrontab(strings.Join(filtered, "\n"))
}

// DomainsOf returns the domains of the managed jobs matching schedule and
// command, as Remove matches them. Callers use it before Remove to know whose
// monitor history the removal orphans.
func DomainsOf(schedule, command string) []string {
	jobs, err := List()
	if err != nil {
		return nil
	}
	schedule, command = normalizeSchedule(schedule), strings.TrimSpace(command)
	var domains []string
	for _, j := range jobs {
		if j.Schedule == schedule && j.Command == command {
			domains = append(domains, j.Domain)
		}
	}
	return domains
}

// RemoveByDomain removes all UWAS-managed cron jobs for a given domain.
func RemoveByDomain(domain string) error {
	if runtimeGOOS == "windows" {
		return fmt.Errorf("cron not supported on Windows")
	}
	defer lockCrontab()()
	existing, err := readCrontab()
	if errors.Is(err, exec.ErrNotFound) {
		return nil // no crontab program, no jobs, as in RenameDomain (F73073)
	}
	if err != nil {
		return err
	}
	lines := strings.Split(existing, "\n")
	var filtered []string
	skipNext := false
	marker := fmt.Sprintf("%s [%s]", uwasMarker, domain)

	for _, line := range lines {
		if skipNext {
			skipNext = false
			if isJobLine(line) {
				continue
			}
		}
		// Match the marker only at the start of the line, as List does: a
		// comment on another domain's job may quote this marker text.
		if strings.HasPrefix(strings.TrimSpace(line), marker) {
			skipNext = true // skip the comment line and the next job line
			continue
		}
		filtered = append(filtered, line)
	}

	return writeCrontab(strings.Join(filtered, "\n"))
}

// RenameDomain re-labels every UWAS-managed job of oldDomain as newDomain in
// one crontab write. A renamed domain's jobs otherwise kept the old label, so
// RemoveByDomain for the new name missed them and they outlived the domain
// (F65401). No crontab binary means no jobs to re-label.
func RenameDomain(oldDomain, newDomain string) error {
	if runtimeGOOS == "windows" || oldDomain == newDomain {
		return nil
	}
	if strings.ContainsAny(newDomain, "\n\r]") {
		return invalidJobError{fmt.Errorf("invalid cron domain %q", newDomain)}
	}
	defer lockCrontab()()
	existing, err := readCrontab()
	if errors.Is(err, exec.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	lines := strings.Split(existing, "\n")
	oldMarker := fmt.Sprintf("%s [%s]", uwasMarker, oldDomain)
	newMarker := fmt.Sprintf("%s [%s]", uwasMarker, newDomain)
	changed := false
	for i, line := range lines {
		// Same start-of-line rule as RemoveByDomain.
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, oldMarker) {
			lines[i] = newMarker + strings.TrimPrefix(trimmed, oldMarker)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return writeCrontab(strings.Join(lines, "\n"))
}

func writeCrontab(content string) error {
	tmp, err := os.CreateTemp("", "uwas-crontab-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return fmt.Errorf("write crontab temp file: %w", err)
	}
	tmp.Close()
	_, err = runCrontab(execCommandFn("crontab", tmp.Name()), false)
	// crontab explains a refusal on stderr.
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return fmt.Errorf("install crontab: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return err
}

func parseCronLine(line string) Job {
	line = strings.TrimSpace(line)
	parts := strings.Fields(line)
	// Cron shorthand schedules (@reboot, @daily, @hourly, …) are a single
	// field followed by the command, not the 5-field numeric schedule. Without
	// this, such a job parses with an empty Schedule and the whole "@reboot …"
	// merged into Command — making it unmatchable by List/Remove (it could
	// never be deleted through the API).
	// Add writes % as \% (cron would otherwise cut the command there); undo it
	// so List/Remove/dedupe see the command that was added.
	unescape := func(cmd string) string { return strings.ReplaceAll(cmd, `\%`, "%") }
	if len(parts) >= 2 && strings.HasPrefix(parts[0], "@") {
		return Job{
			Schedule: parts[0],
			Command:  unescape(restAfterFields(line, 1)),
		}
	}
	if len(parts) < 6 {
		return Job{Command: line}
	}
	return Job{
		Schedule: strings.Join(parts[:5], " "),
		Command:  unescape(restAfterFields(line, 5)),
	}
}

// restAfterFields returns line (already trimmed) with its first n
// whitespace-separated fields removed, keeping the remainder byte-for-byte so
// runs of spaces inside the command survive a crontab round trip.
func restAfterFields(line string, n int) string {
	rest := line
	for i := 0; i < n; i++ {
		rest = strings.TrimLeft(rest, " \t")
		end := strings.IndexAny(rest, " \t")
		if end < 0 {
			return ""
		}
		rest = rest[end:]
	}
	return strings.TrimLeft(rest, " \t")
}
