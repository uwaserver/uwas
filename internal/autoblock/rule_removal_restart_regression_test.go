package autoblock

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

const ruleIP = "203.0.113.5"

// ruleHost is the kernel firewall as seen by one or more server processes.
type ruleHost struct{ rules map[string]bool }

func (h *ruleHost) start(t *testing.T, path string) *Blocker {
	b := testBlocker(t, func(c *Config) { c.FirewallSync = true; c.PersistPath = path })
	b.SetFirewall(func(ip, _ string) error { h.rules[ip] = true; return nil },
		func(ip string) error { delete(h.rules, ip); return nil })
	return b
}

func drainFirewall(b *Blocker) {
	for {
		select {
		case op := <-b.fwQueue:
			b.runFirewallOp(op)
		default:
			return
		}
	}
}

// flushState is what the save worker does on shutdown: write what was requested.
func flushState(b *Blocker) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b.saveWorker(ctx)
}

// F73220: a rule removal still queued at shutdown was in neither the block list
// nor the state file, so the address stayed denied in the kernel for good.
func TestQueuedRuleRemovalSurvivesRestart(t *testing.T) {
	run := func(t *testing.T, drainBeforeStop bool) (left, listed bool, second *Blocker, h *ruleHost) {
		h = &ruleHost{rules: map[string]bool{}}
		path := filepath.Join(t.TempDir(), "autoblock.json")
		b := h.start(t, path)
		if err := b.Block(ruleIP, "", time.Hour); err != nil {
			t.Fatal(err)
		}
		drainFirewall(b)
		flushState(b)
		if err := b.Unblock(ruleIP); err != nil {
			t.Fatal(err)
		}
		if drainBeforeStop {
			drainFirewall(b)
		}
		flushState(b)
		next := h.start(t, path)
		next.expire()
		drainFirewall(next)
		return h.rules[ruleIP], len(next.List()) > 0, next, h
	}
	if left, _, _, _ := run(t, true); left {
		t.Fatal("control: a removal that ran before the restart left the rule")
	}
	t.Log("CONTROL OK")
	left, listed, next, h := run(t, false)
	t.Logf("EXPECTED: rule left=false blocked=false\nACTUAL: rule left=%v blocked=%v", left, listed)
	if left || listed {
		t.Fatal("PROBLEM CONFIRMED: the unblocked address is still denied in the firewall")
	}
	// Once removed, the next restart must not touch the address again: the
	// operator may have added a rule of their own.
	flushState(next)
	h.rules[ruleIP] = true
	last := h.start(t, next.cfg.PersistPath)
	last.expire()
	drainFirewall(last)
	if !h.rules[ruleIP] {
		t.Fatal("a removal already delivered was repeated after the next restart")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// A block imposed again before the restart keeps its rule.
func TestReblockedAddressKeepsItsRuleAfterRestart(t *testing.T) {
	h := &ruleHost{rules: map[string]bool{}}
	path := filepath.Join(t.TempDir(), "autoblock.json")
	b := h.start(t, path)
	for _, step := range []func() error{
		func() error { return b.Block(ruleIP, "", time.Hour) },
		func() error { drainFirewall(b); return b.Unblock(ruleIP) },
		func() error { return b.Block(ruleIP, "", time.Hour) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	flushState(b)
	next := h.start(t, path)
	next.expire()
	drainFirewall(next)
	if !h.rules[ruleIP] || len(next.List()) != 1 {
		t.Fatalf("rule=%v blocks=%d, want the block and its rule", h.rules[ruleIP], len(next.List()))
	}
}

// F73221: the state file is usually written before ufw has finished, and
// nothing wrote it again once the rule was in. A block that then ran out while
// the server was down had no recorded rule, so nothing ever removed it.
func TestRuleInstalledAfterTheSaveIsRecorded(t *testing.T) {
	run := func(t *testing.T, saveFirst bool) bool {
		h := &ruleHost{rules: map[string]bool{}}
		path := filepath.Join(t.TempDir(), "autoblock.json")
		b := h.start(t, path)
		if err := b.Block(ruleIP, "", time.Nanosecond); err != nil { // over by the next start
			t.Fatal(err)
		}
		if saveFirst {
			flushState(b)
		}
		drainFirewall(b)
		flushState(b)
		next := h.start(t, path)
		next.expire()
		drainFirewall(next)
		return h.rules[ruleIP]
	}
	if run(t, false) {
		t.Fatal("control: a rule recorded in the state file was not removed")
	}
	t.Log("CONTROL OK")
	left := run(t, true)
	t.Logf("EXPECTED: rule left=false\nACTUAL: rule left=%v", left)
	if left {
		t.Fatal("PROBLEM CONFIRMED: the expired block's rule stays in the firewall")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
