package firewall

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Enabling ufw over a remote connection is the classic way to lock yourself
// out: one missing allow rule for SSH and the session dies with no way back.
// Two guards live here. EnableWithRollback allows the ports UWAS needs before
// it enables, and — like a network switch's "commit confirmed" — schedules an
// automatic disable unless the operator confirms they still have access. And
// getUFWStatus learns to show rules that were staged while ufw is inactive, so
// the panel does not look empty right when the operator is trying to prepare.

var (
	rbMu       sync.Mutex
	rbTimer    *time.Timer
	rbDeadline time.Time

	// rbGen changes with every new, confirmed or cancelled rollback, so one
	// that is already running notices that it is no longer wanted.
	rbGen int

	// rbStatePath holds the deadline (unix nanoseconds) of an unconfirmed
	// enable, so a rollback outlives this process: ufw stays enabled across a
	// UWAS restart, a crash, a self-update or a reboot, the timer does not
	// (F73590). Empty, for no file, until ResumeRollback names it.
	rbStatePath string

	// rbRetryDelay is the wait before a failed `ufw disable` is tried again.
	rbRetryDelay = 10 * time.Second
)

// maxRollbackResume bounds the wait taken from a saved deadline: after the
// clock was set back it would lie arbitrarily far ahead.
const maxRollbackResume = 10 * time.Minute

// ResumeRollback makes path the place where a pending rollback is kept and
// picks up the one an earlier process left there: overdue, the firewall is
// disabled before it returns; otherwise that is scheduled for the time left.
// It reports whether there was one and how long it still has.
func ResumeRollback(path string) (found bool, left time.Duration) {
	rbMu.Lock()
	rbStatePath = path
	data, err := os.ReadFile(path)
	if err != nil {
		rbMu.Unlock()
		return false, 0
	}
	// An unreadable deadline still means "enabled, never confirmed".
	if ns, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil {
		left = min(max(time.Until(time.Unix(0, ns)), 0), maxRollbackResume)
	}
	rbGen++
	gen := rbGen
	if left > 0 {
		armRollbackLocked(gen, left)
	}
	rbMu.Unlock()
	if left == 0 {
		rollBack(gen)
	}
	return true, left
}

// armRollbackLocked schedules rollBack(gen). The caller holds rbMu.
func armRollbackLocked(gen int, after time.Duration) {
	rbDeadline = time.Now().Add(after)
	rbTimer = time.AfterFunc(after, func() {
		rbMu.Lock()
		if rbGen != gen {
			rbMu.Unlock()
			return
		}
		rbTimer = nil
		rbDeadline = time.Time{}
		rbMu.Unlock()
		rollBack(gen)
	})
}

// rollBack disables the firewall and forgets the saved rollback. When ufw
// fails (another process holds its lock) it is tried again until it works or
// the operator confirms or disables the firewall.
func rollBack(gen int) {
	err := execCommandFn("ufw", "disable").Run()
	if err == nil {
		dropStagedDefaultDeny()
	}
	rbMu.Lock()
	defer rbMu.Unlock()
	if rbGen != gen {
		return
	}
	if err != nil {
		armRollbackLocked(gen, rbRetryDelay)
		return
	}
	saveRollbackLocked(time.Time{})
}

// saveRollbackLocked records the deadline of the pending rollback; zero means
// there is none. Best effort: the timer works without it. It is synced because
// a power cycle is what a locked-out operator tries first.
func saveRollbackLocked(deadline time.Time) {
	if rbStatePath == "" {
		return
	}
	if deadline.IsZero() {
		_ = os.Remove(rbStatePath)
		return
	}
	f, err := os.OpenFile(rbStatePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(strconv.FormatInt(deadline.UnixNano(), 10))
	_ = f.Sync()
	_ = f.Close()
}

// EnableWithRollback allows allowPorts (best effort — an already-present or
// invalid rule is not fatal), enables the firewall, then schedules an automatic
// Disable after `within` unless ConfirmEnable cancels it first. A `within` of 0
// enables with no rollback.
//
// Each entry is a port ("80") or "port/proto" ("443/udp"). Bare ports default
// to tcp. UDP/443 is required for HTTP/3 (QUIC).
//
// The allow-first order matters: `ufw enable` starts denying immediately, so a
// rule added afterwards would race the dropped connection.
func EnableWithRollback(within time.Duration, allowPorts []string) error {
	// Clean duplicates left by earlier enable cycles while we can still see
	// staged/numbered rules, then ensure UWAS ports, then an explicit bottom
	// deny-any row (visible in the panel — not only the invisible UFW policy).
	DeduplicateRules()
	// A default deny staged earlier would stay above the allows that follow it
	// and cut the server off, SSH included; it is added again below (F73219).
	dropStagedDefaultDeny()

	for _, p := range allowPorts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		port, proto := p, "tcp"
		if i := strings.IndexByte(p, '/'); i >= 0 {
			port, proto = p[:i], p[i+1:]
		}
		_ = AllowPort(port, proto)
	}

	_ = execCommandFn("ufw", "default", "deny", "incoming").Run()
	_ = execCommandFn("ufw", "default", "allow", "outgoing").Run()
	_ = EnsureDefaultDenyAtBottom()

	if within > 0 {
		// Before ufw starts to deny, so a crash right after it is covered.
		rbMu.Lock()
		saveRollbackLocked(time.Now().Add(within))
		rbMu.Unlock()
	}
	if err := Enable(); err != nil {
		rbMu.Lock()
		saveRollbackLocked(rbDeadline) // an earlier enable's, if still pending
		rbMu.Unlock()
		return err
	}

	DeduplicateRules()

	if within > 0 {
		rbMu.Lock()
		if rbTimer != nil {
			rbTimer.Stop()
		}
		rbGen++
		gen := rbGen
		rbDeadline = time.Now().Add(within)
		saveRollbackLocked(rbDeadline)
		var t *time.Timer
		t = time.AfterFunc(within, func() {
			// A fired timer whose callback has not yet taken rbMu may already
			// have been confirmed, cancelled or replaced; only the timer that
			// is still current may disable.
			rbMu.Lock()
			if rbTimer != t {
				rbMu.Unlock()
				return
			}
			rbTimer = nil
			rbDeadline = time.Time{}
			rbMu.Unlock()
			rollBack(gen)
		})
		rbTimer = t
		rbMu.Unlock()
	} else {
		// "No rollback" must also retire one scheduled by an earlier,
		// unconfirmed call, or it would later disable this firewall.
		cancelRollback()
	}
	return nil
}

// ConfirmEnable cancels a pending rollback. Returns true if one was pending.
func ConfirmEnable() bool {
	rbMu.Lock()
	defer rbMu.Unlock()
	if rbTimer == nil {
		return false
	}
	rbTimer.Stop()
	rbTimer = nil
	rbDeadline = time.Time{}
	rbGen++
	saveRollbackLocked(time.Time{})
	return true
}

// cancelRollback clears any pending rollback without disabling. Called from a
// manual Disable so a timer does not later fire against a firewall the operator
// already turned off (and maybe re-enabled by hand).
func cancelRollback() {
	rbMu.Lock()
	if rbTimer != nil {
		rbTimer.Stop()
		rbTimer = nil
	}
	rbDeadline = time.Time{}
	rbGen++
	saveRollbackLocked(time.Time{})
	rbMu.Unlock()
}

// rollbackStatus reports whether an automatic disable is pending and how many
// seconds remain.
func rollbackStatus() (bool, int) {
	rbMu.Lock()
	defer rbMu.Unlock()
	if rbTimer == nil || rbDeadline.IsZero() {
		return false, 0
	}
	left := int(time.Until(rbDeadline).Round(time.Second).Seconds())
	if left < 0 {
		left = 0
	}
	return true, left
}

// stagedRules parses `ufw show added`, which lists rules even while ufw is
// inactive — unlike `ufw status`, which shows nothing until enabled. This is
// what lets the panel display rules the operator is preparing before they flip
// the firewall on.
func stagedRules() []Rule {
	out, err := execCommandFn("ufw", "show", "added").Output()
	if err != nil {
		return nil
	}
	var rules []Rule
	pos := 0
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		// Lines look like: "ufw allow 22/tcp" or "ufw deny from 1.2.3.4".
		rest, ok := strings.CutPrefix(line, "ufw ")
		if !ok {
			continue
		}
		pos++
		// The comment is free text: split it off before reading the rule (F73090).
		rest, comment, _ := strings.Cut(rest, " comment '")
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		r := Rule{Comment: strings.TrimSuffix(comment, "'"), pos: pos}
		switch strings.ToLower(fields[0]) {
		case "allow":
			r.Action = "ALLOW"
		case "deny":
			r.Action = "DENY"
		case "reject":
			r.Action = "REJECT"
		case "limit":
			r.Action = "LIMIT"
		default:
			continue
		}
		// Find a port/proto token ("22/tcp" or "443") or a from-address.
		// Also handles: "from 1.2.3.4 to any port 3306 proto tcp" and
		// "from any to any". Whatever narrows the rule beyond that (direction,
		// interface, destination, source port, app profile) goes into scope,
		// so it is never taken for the plain inbound rule (F73089).
		var scope []string
		dir, side := "IN", ""
		for i := 1; i < len(fields); i++ {
			f := fields[i]
			next := ""
			if i+1 < len(fields) {
				next = fields[i+1]
			}
			switch f {
			case "from":
				side = f
				if next != "any" {
					r.From = next
				}
				i++
			case "to":
				side = f
				if next != "any" {
					scope = append(scope, next)
				}
				i++
			case "in", "log", "log-all":
			case "out":
				dir = "OUT"
			case "on":
				scope = append(scope, "on", next)
				i++
			case "port":
				if side == "from" {
					scope = append(scope, "from port", next)
				} else {
					r.Port, r.To = next, next
				}
				i++
			case "proto":
				r.Proto = next
				i++
			default:
				if isPortToken(f) {
					r.Port, r.Proto, _ = strings.Cut(f, "/")
					r.To = f
				} else {
					scope = append(scope, f)
				}
			}
		}
		if len(scope) > 0 || dir != "IN" {
			r.scope = strings.Join(scope, " ") + "|" + dir
		}
		rules = append(rules, r)
	}
	return rules
}
