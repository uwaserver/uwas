package autoblock

import (
	"path/filepath"
	"testing"
	"time"
)

// F73091: detections persisted under dry_run were loaded back after the
// operator switched to enforcement (docs/ddos-autoblock.md, step 4). They stayed
// unenforced, and trip() saw "already blocked", so exactly the addresses the
// calibration had found could not be blocked until those entries ran out.
func TestDryRunEntriesDoNotShieldAfterEnforcementStarts(t *testing.T) {
	flood := func(b *Blocker) (bool, []Entry) {
		a := mustAddr(t, "203.0.113.90")
		for i := 0; i < 10; i++ {
			b.ConnOpened(a)
			b.ConnClosed(a, false)
		}
		return b.Blocked(a), b.List()
	}
	open := func(path string, dry bool) *Blocker {
		return testBlocker(t, func(c *Config) { c.PersistPath = path; c.DryRun = dry })
	}

	if blocked, _ := flood(open(filepath.Join(t.TempDir(), "s.json"), false)); !blocked {
		t.Fatal("control: a flood must be blocked with enforcement on")
	}
	path := filepath.Join(t.TempDir(), "s.json")
	dry := open(path, true)
	if blocked, list := flood(dry); blocked || len(list) != 1 {
		t.Fatalf("control: dry run detects without blocking, got %v %v", blocked, list)
	}
	dry.save()
	if n := len(open(path, true).List()); n != 1 {
		t.Fatalf("control: a restart that stays in dry run keeps its detections, got %d", n)
	}
	t.Log("CONTROL OK")

	if blocked, list := flood(open(path, false)); !blocked {
		t.Fatalf("PROBLEM CONFIRMED: EXPECTED: flood blocked after dry_run: false; ACTUAL: not blocked, entries %+v", list)
	}
}

// F73092: a removal the firewall refused (ufw and xtables fail while another
// process holds their lock) was logged at debug level and forgotten. The block
// was gone from memory and the state file, so the kernel rule stayed forever.
func TestFailedRuleRemovalIsRetried(t *testing.T) {
	run := func(unblockErrs int, blockErr error, load bool) (rule bool, removes, pending int) {
		path := filepath.Join(t.TempDir(), "s.json")
		const ip = "203.0.113.5"
		mk := func() *Blocker {
			b := testBlocker(t, func(c *Config) { c.FirewallSync = true; c.PersistPath = path })
			b.SetFirewall(
				func(string, string) error {
					if blockErr == nil {
						rule = true
					}
					return blockErr
				},
				func(string) error {
					removes++
					if removes <= unblockErrs {
						return errBusy
					}
					rule = false
					return nil
				})
			return b
		}
		b := mk()
		drain := func() {
			for len(b.fwQueue) > 0 {
				b.runFirewallOp(<-b.fwQueue)
			}
		}
		if err := b.Block(ip, "", time.Hour); err != nil {
			t.Fatal(err)
		}
		drain()
		if load { // the rule was installed by the previous process
			b.save()
			b = mk()
		}
		if err := b.Unblock(ip); err != nil {
			t.Fatal(err)
		}
		drain()
		for i := 0; i < 4; i++ {
			b.expire()
			drain()
		}
		return rule, removes, len(b.fwPending)
	}

	if rule, n, p := run(0, nil, false); rule || n != 1 || p != 0 {
		t.Fatalf("control: rule=%v removes=%d pending=%d", rule, n, p)
	}
	// No rule was ever installed (no backend): nothing to retry.
	if _, n, p := run(99, errBusy, false); n != 1 || p != 0 {
		t.Fatalf("control: uninstalled rule: removes=%d pending=%d", n, p)
	}
	t.Log("CONTROL OK")

	for _, load := range []bool{false, true} {
		if rule, n, p := run(2, nil, load); rule || n != 3 || p != 0 {
			t.Errorf("PROBLEM CONFIRMED (restart=%v): EXPECTED: rule removed on the 3rd try; ACTUAL: rule still installed=%v, tries=%d, pending=%d", load, rule, n, p)
		}
	}
}

type busyError struct{}

func (busyError) Error() string { return "ufw: another app is currently holding the xtables lock" }

var errBusy = busyError{}
