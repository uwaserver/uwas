package router

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73143: the block list is loaded from disk on start, but List returned only
// hosts that had sent a request since, so after a restart the panel showed no
// blocked hosts and offered no way to unblock one.
func TestListIncludesBlockedHostsAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "blocked-hosts.txt")
	first := NewUnknownHostTracker()
	first.SetPersistPath(path)
	for _, h := range []string{"b.test", "a.test", "c.test"} {
		first.Record(h)
		first.Block(h)
	}
	if got := first.List(); len(got) != 3 || !got[0].Blocked {
		t.Fatalf("control: before the restart List = %+v", got)
	}
	t.Log("CONTROL OK: three blocked hosts listed before the restart")

	second := NewUnknownHostTracker()
	second.SetPersistPath(path)
	if !second.IsBlocked("a.test") {
		t.Fatal("control: the block itself did not survive the restart")
	}
	var got []string
	for _, e := range second.List() {
		if e.Blocked {
			got = append(got, e.Host)
		}
	}
	t.Logf("EXPECTED: [a.test b.test c.test] listed as blocked after the restart")
	t.Logf("ACTUAL: %v", got)
	if strings.Join(got, " ") != "a.test b.test c.test" {
		t.Fatalf("PROBLEM CONFIRMED: blocked hosts listed after restart = %v", got)
	}

	// A host that never sent a request has no first/last seen to report.
	b, err := json.Marshal(second.List()[0])
	if err != nil || strings.Contains(string(b), "0001-01-01") {
		t.Errorf("entry without requests = %s, %v; want no zero timestamps", b, err)
	}
}

func TestListBlockedHostEdgeCases(t *testing.T) {
	tr := NewUnknownHostTracker()
	tr.Record("busy.test")
	tr.Record("busy.test")
	tr.Block("quiet.test")
	tr.Block("seen.test")
	tr.Record("seen.test")
	got := tr.List()
	if len(got) != 3 || got[0].Host != "busy.test" || got[1].Host != "seen.test" || got[2].Host != "quiet.test" {
		t.Fatalf("List = %+v, want busy, seen, quiet, each once", got)
	}
	tr.Unblock("quiet.test")
	tr.Dismiss("seen.test")
	if got := tr.List(); len(got) != 1 || got[0].Host != "busy.test" {
		t.Fatalf("after unblock and dismiss List = %+v, want only busy.test", got)
	}
	// Garbage in the file must not surface.
	p := filepath.Join(t.TempDir(), "b.txt")
	if err := os.WriteFile(p, []byte("# note\n\n127.0.0.1\nX.test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr = NewUnknownHostTracker()
	tr.SetPersistPath(p)
	if got := tr.List(); len(got) != 1 || got[0].Host != "x.test" {
		t.Fatalf("List = %+v, want only x.test", got)
	}
}
