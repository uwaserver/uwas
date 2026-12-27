package autoblock

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// apply installs a block. It is the single path through which every block —
// automatic or manual — is written, so persistence, firewall sync and the
// lock-free snapshot can never drift apart.
func (b *Blocker) apply(a netip.Addr, reason string, hits, level int, dur time.Duration) {
	now := time.Now()
	e := &Entry{
		IP:        a.String(),
		Reason:    reason,
		Hits:      hits,
		Level:     level,
		BlockedAt: now,
		ExpiresAt: now.Add(dur),
		DryRun:    b.cfg.DryRun,
	}

	b.mu.Lock()
	b.blocked[a] = e
	b.history[a] = level
	b.trimHistory()
	if e.DryRun {
		b.viewDel(a) // detected but not enforced
	} else {
		b.viewAdd(a)
	}
	b.mu.Unlock()

	if b.cfg.DryRun {
		b.log.Warn("autoblock (dry-run, not enforced)",
			"ip", e.IP, "reason", reason, "hits", hits, "would_block_for", dur.String())
		b.requestSave()
		return
	}

	b.log.Warn("autoblock",
		"ip", e.IP, "reason", reason, "hits", hits, "level", level, "duration", dur.String())

	if b.fwEnabled.Load() && b.fwBlock != nil {
		select {
		case b.fwQueue <- fwOp{ip: e.IP}:
		default:
			// Queue full: the in-memory block still holds, we just do not get
			// the kernel-level drop. Losing the rule is better than blocking
			// the accept loop behind a saturated ufw.
			b.log.Warn("autoblock firewall queue full, memory-only block", "ip", e.IP)
		}
	}
	b.requestSave()
}

// Block adds a manual block. dur of 0 uses the configured base duration; a
// negative dur means permanent.
func (b *Blocker) Block(ip, reason string, dur time.Duration) error {
	a, ok := ParseAddr(ip)
	if !ok {
		return fmt.Errorf("invalid IP address: %s", ip)
	}
	if b.Safe(a) {
		return fmt.Errorf("refusing to block %s: address is whitelisted or in a reserved range", a)
	}
	if reason == "" {
		reason = ReasonManual
	}
	if dur == 0 {
		dur = b.cfg.BlockDuration
	}

	now := time.Now()
	e := &Entry{IP: a.String(), Reason: reason, Level: 1, BlockedAt: now}
	if dur > 0 {
		e.ExpiresAt = now.Add(dur)
	}

	b.mu.Lock()
	if prev, exists := b.history[a]; exists {
		e.Level = prev + 1
	}
	b.blocked[a] = e
	b.history[a] = e.Level
	b.trimHistory()
	b.viewAdd(a)
	b.mu.Unlock()

	b.log.Info("manual block", "ip", e.IP, "reason", reason, "duration", dur.String())
	if b.fwEnabled.Load() && b.fwBlock != nil {
		select {
		case b.fwQueue <- fwOp{ip: e.IP}:
		default:
		}
	}
	b.requestSave()
	return nil
}

// Unblock removes a block and clears the escalation history, so an IP an
// operator has deliberately cleared does not come back at level 4.
func (b *Blocker) Unblock(ip string) error {
	a, ok := ParseAddr(ip)
	if !ok {
		return fmt.Errorf("invalid IP address: %s", ip)
	}

	b.mu.Lock()
	_, existed := b.blocked[a]
	delete(b.blocked, a)
	delete(b.history, a)
	b.viewDel(a)
	b.mu.Unlock()

	if !existed {
		return fmt.Errorf("%s is not blocked", a)
	}
	b.log.Info("autoblock removed", "ip", a.String())
	b.queueRemove(a.String())
	b.requestSave()
	return nil
}

// List returns active blocks, newest first.
func (b *Blocker) List() []Entry {
	b.mu.Lock()
	out := make([]Entry, 0, len(b.blocked))
	for _, e := range b.blocked {
		out = append(out, *e)
	}
	b.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].BlockedAt.After(out[j].BlockedAt) })
	return out
}

// Stats summarises the current state for the admin API and metrics.
func (b *Blocker) Stats() map[string]any {
	if b == nil {
		return map[string]any{"enabled": false}
	}
	byReason := map[string]int{}
	b.mu.Lock()
	total := len(b.blocked)
	for _, e := range b.blocked {
		byReason[e.Reason]++
	}
	b.mu.Unlock()

	return map[string]any{
		"enabled":        b.cfg.Enabled,
		"dry_run":        b.cfg.DryRun,
		"firewall_sync":  b.fwEnabled.Load(),
		"active_blocks":  total,
		"total_detected": b.detectedN.Load(),
		"by_reason":      byReason,
		"window":         b.cfg.Window.String(),
		"thresholds": map[string]int{
			"connections": b.cfg.MaxConnections,
			"aborts":      b.cfg.MaxAborts,
			"concurrent":  b.cfg.MaxConcurrent,
			"waf":         b.cfg.MaxWAFHits,
			"rate":        b.cfg.MaxRateHits,
			"notfound":    b.cfg.MaxNotFound,
		},
	}
}

// Start runs expiry, counter GC, firewall synchronisation and state saving
// until ctx is cancelled.
func (b *Blocker) Start(ctx context.Context) {
	if b == nil || !b.cfg.Enabled {
		return
	}
	// Join the workers on the way out: the final state save runs after ctx
	// is cancelled, and a caller that sees Start return must be able to
	// treat the state as flushed (F2261).
	var workers sync.WaitGroup
	defer joinWorkers(&workers, b.log)
	workers.Add(2)
	go func() { defer workers.Done(); b.firewallWorker(ctx) }()
	go func() { defer workers.Done(); b.saveWorker(ctx) }()

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.expire()
			b.gcTracks()
		}
	}
}

// workerJoinTimeout bounds how long Start waits for its workers after ctx is
// cancelled. The final save is quick; a ufw call is not guaranteed to be (it
// takes a global lock and runs without a timeout), and one hung call must not
// hold the whole server shutdown (F2951).
var workerJoinTimeout = 3 * time.Second

func joinWorkers(workers *sync.WaitGroup, log *logger.Logger) {
	done := make(chan struct{})
	go func() { workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(workerJoinTimeout):
		log.Warn("autoblock workers still busy at shutdown, not waiting any longer")
	}
}

// expire lifts blocks whose term is up and releases their firewall rules.
func (b *Blocker) expire() {
	now := time.Now()
	var lifted []string

	b.mu.Lock()
	for a, e := range b.blocked {
		if e.Expired(now) {
			delete(b.blocked, a)
			b.viewDel(a)
			lifted = append(lifted, e.IP)
		}
	}
	b.mu.Unlock()

	for _, ip := range lifted {
		b.log.Info("autoblock expired", "ip", ip)
		b.queueRemove(ip)
	}
	b.retryPendingRemoves()
	if len(lifted) > 0 {
		b.requestSave()
	}
}

// queueRemove schedules a firewall rule removal. If the queue is full the
// removal is parked in fwPending instead of dropped, and expire retries it.
func (b *Blocker) queueRemove(ip string) {
	if b.fwUnlock == nil {
		return
	}
	select {
	case b.fwQueue <- fwOp{ip: ip, remove: true}:
	default:
		b.mu.Lock()
		b.parkRemoveLocked(ip)
		b.mu.Unlock()
		b.log.Warn("autoblock firewall queue full, rule removal deferred", "ip", ip)
	}
}

// parkRemoveLocked leaves a rule removal for expire to retry. Caller holds b.mu.
func (b *Blocker) parkRemoveLocked(ip string) {
	if b.fwPending == nil {
		b.fwPending = make(map[string]struct{})
	}
	b.fwPending[ip] = struct{}{}
}

// retryPendingRemoves re-queues parked removals. An IP that has been blocked
// again since is skipped and forgotten: its rule is wanted now.
func (b *Blocker) retryPendingRemoves() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ip := range b.fwPending {
		if a, ok := ParseAddr(ip); ok {
			if e := b.blocked[a]; e != nil && !e.DryRun {
				delete(b.fwPending, ip)
				continue
			}
		}
		select {
		case b.fwQueue <- fwOp{ip: ip, remove: true}:
			delete(b.fwPending, ip)
		default:
			return
		}
	}
}

// gcTracks drops counters for IPs that have gone quiet, so a long-running
// server does not accumulate one map entry per source address ever seen.
func (b *Blocker) gcTracks() {
	cutoff := time.Now().Add(-2 * b.cfg.Window)
	for i := range b.shards {
		sh := &b.shards[i]
		sh.mu.Lock()
		sh.dropQuiet(cutoff)
		sh.mu.Unlock()
	}
}

// firewallWorker drains queued ufw operations one at a time. Serialising them
// matters: ufw takes a global lock and concurrent invocations fail outright.
func (b *Blocker) firewallWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case op := <-b.fwQueue:
			b.runFirewallOp(op)
		}
	}
}

func (b *Blocker) runFirewallOp(op fwOp) {
	if op.remove {
		if b.fwUnlock == nil {
			return
		}
		if b.ruleWanted(op.ip) {
			// The IP was blocked again after this removal was queued (expire,
			// Unblock and liftSafeBlocks queue it after dropping the lock). The
			// re-block queued its own add before us, so removing now would
			// leave a live block with no kernel rule. A block imposed after
			// this check queues its add behind this op, so it is safe.
			return
		}
		err := b.fwUnlock(op.ip)
		b.mu.Lock()
		defer b.mu.Unlock()
		if err == nil {
			delete(b.fwRules, op.ip)
			b.requestSave() // the state file may list it in StaleRules
			return
		}
		b.log.Debug("autoblock firewall unblock failed", "ip", op.ip, "error", err)
		// ufw and iptables fail while another process holds their lock. If the
		// rule is installed, nothing else would ever remove it: retry from
		// expire (F73092).
		if _, installed := b.fwRules[op.ip]; installed {
			b.parkRemoveLocked(op.ip)
		}
		return
	}
	if b.fwBlock == nil {
		return
	}
	if err := b.fwBlock(op.ip, "uwas-autoblock"); err != nil {
		b.log.Warn("autoblock firewall rule failed, memory-only block still active",
			"ip", op.ip, "error", err)
		return
	}
	b.mu.Lock()
	b.fwRules[op.ip] = struct{}{}
	if a, ok := ParseAddr(op.ip); ok {
		if e := b.blocked[a]; e != nil {
			e.Firewall = true
		}
	}
	b.mu.Unlock()
	// The save requested by the block usually ran before ufw was done, so the
	// file does not know about the rule yet (F73221).
	b.requestSave()
}

// ruleWanted reports whether ip has an enforced block right now, i.e. whether
// its firewall rule must stay.
func (b *Blocker) ruleWanted(ip string) bool {
	a, ok := ParseAddr(ip)
	if !ok {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.blocked[a]
	return e != nil && !e.DryRun
}

// requestSave coalesces save requests: a flood produces thousands of blocks a
// minute and each one must not become a disk write.
func (b *Blocker) requestSave() {
	select {
	case b.saveOnce <- struct{}{}:
	default:
	}
}

func (b *Blocker) saveWorker(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	dirty := false
	for {
		select {
		case <-ctx.Done():
			// A save requested just before shutdown may still be queued;
			// select chose Done over it, so take it before deciding (F2230).
			select {
			case <-b.saveOnce:
				dirty = true
			default:
			}
			if dirty {
				b.save()
			}
			return
		case <-b.saveOnce:
			dirty = true
		case <-ticker.C:
			if dirty {
				b.save()
				dirty = false
			}
		}
	}
}

// persisted is the on-disk shape. History is kept alongside the active blocks
// so escalation survives a restart.
type persisted struct {
	Blocks  []Entry        `json:"blocks"`
	History map[string]int `json:"history,omitempty"`
	// StaleRules are IPs whose kernel rule is installed although no saved
	// block accounts for it: the removal was still queued or being retried.
	StaleRules []string  `json:"stale_rules,omitempty"`
	Saved      time.Time `json:"saved"`
}

func (b *Blocker) save() {
	if b.cfg.PersistPath == "" {
		return
	}
	b.mu.Lock()
	st := persisted{
		Blocks:  make([]Entry, 0, len(b.blocked)),
		History: make(map[string]int, len(b.history)),
		Saved:   time.Now(),
	}
	for _, e := range b.blocked {
		st.Blocks = append(st.Blocks, *e)
	}
	for a, lvl := range b.history {
		st.History[a.String()] = lvl
	}
	for ip := range b.fwRules {
		if a, ok := ParseAddr(ip); ok {
			if e := b.blocked[a]; e != nil && e.Firewall && !e.DryRun {
				continue
			}
		}
		st.StaleRules = append(st.StaleRules, ip)
	}
	b.mu.Unlock()

	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	// Write-then-rename so a crash mid-write cannot leave a truncated file
	// that silently drops every active block on the next boot.
	tmp := b.cfg.PersistPath + ".tmp"
	if err := os.MkdirAll(filepath.Dir(b.cfg.PersistPath), 0o755); err != nil {
		b.log.Debug("autoblock state dir", "error", err)
		return
	}
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		b.log.Debug("autoblock state write", "error", err)
		return
	}
	if err := os.Rename(tmp, b.cfg.PersistPath); err != nil {
		b.log.Debug("autoblock state rename", "error", err)
		if rmErr := os.Remove(tmp); rmErr != nil {
			b.log.Debug("autoblock temp file cleanup", "error", rmErr)
		}
	}
}

func (b *Blocker) load() {
	if b.cfg.PersistPath == "" {
		return
	}
	data, err := os.ReadFile(b.cfg.PersistPath)
	if err != nil {
		if !os.IsNotExist(err) {
			b.log.Warn("autoblock state file unreadable, starting empty", "path", b.cfg.PersistPath, "error", err)
		}
		return
	}
	var st persisted
	repair := false
	if err := json.Unmarshal(data, &st); err != nil {
		// A torn write (power loss after the rename, a full disk) leaves a
		// file that no longer parses as a whole. Dropping it silently lost
		// every active block, and the next save overwrote the evidence; keep
		// what parses, keep a copy and say so (F15300).
		st = salvagePersisted(data)
		keep := b.cfg.PersistPath + ".corrupt"
		if werr := os.WriteFile(keep, data, 0o600); werr != nil {
			keep = ""
		}
		b.log.Warn("autoblock state file is damaged; recovered what parsed",
			"path", b.cfg.PersistPath, "blocks", len(st.Blocks), "error", err, "kept_copy", keep)
		repair = len(st.Blocks) > 0 || len(st.History) > 0 || len(st.StaleRules) > 0
	}

	now := time.Now()
	b.mu.Lock()
	for i := range st.Blocks {
		e := st.Blocks[i]
		a, ok := ParseAddr(e.IP)
		if !ok {
			continue
		}
		if e.DryRun && !b.cfg.DryRun {
			// Seen during calibration, never enforced. Kept, it would count as
			// "already blocked" and shield the address from a real block (F73091).
			continue
		}
		if e.Firewall && !e.DryRun {
			b.fwRules[a.String()] = struct{}{}
		}
		if e.Expired(now) || b.Safe(a) {
			// The block lapsed while we were down, or the IP is whitelisted
			// now. Its kernel rule is still installed and nothing else knows
			// about it any more, so park the removal for expire to deliver.
			if e.Firewall && !e.DryRun {
				b.parkRemoveLocked(a.String())
			}
			continue
		}
		cp := e
		b.blocked[a] = &cp
	}
	for _, ip := range st.StaleRules {
		// Stopped before the removal ran; without this nothing would ever
		// lift the rule (F73220). Expire skips it if the IP is blocked again.
		if a, ok := ParseAddr(ip); ok {
			b.fwRules[a.String()] = struct{}{}
			b.parkRemoveLocked(a.String())
		}
	}
	for ip, lvl := range st.History {
		if a, ok := ParseAddr(ip); ok {
			b.history[a] = lvl
		}
	}
	b.publish()
	n := len(b.blocked)
	b.mu.Unlock()

	if n > 0 {
		b.log.Info("autoblock state restored", "blocks", n, "path", b.cfg.PersistPath)
	}
	if repair {
		// Rewrite the file from the recovered state so a second restart does
		// not depend on the damaged copy.
		b.save()
	}
}

// salvagePersisted reads as much of a damaged state file as still parses: the
// complete block entries before the damage and, when it is intact, the
// history. Nothing after the first syntax error is trusted.
func salvagePersisted(data []byte) persisted {
	var st persisted
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return st
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return st
		}
		key, _ := t.(string)
		switch key {
		case "blocks":
			if t, err := dec.Token(); err != nil || t != json.Delim('[') {
				return st
			}
			for dec.More() {
				var e Entry
				if err := dec.Decode(&e); err != nil {
					return st
				}
				st.Blocks = append(st.Blocks, e)
			}
			if _, err := dec.Token(); err != nil {
				return st
			}
		case "history":
			if err := dec.Decode(&st.History); err != nil {
				return st
			}
		case "stale_rules":
			if err := dec.Decode(&st.StaleRules); err != nil {
				return st
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return st
			}
		}
	}
	return st
}
