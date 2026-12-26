package cronjob

import "testing"

// F72963: a site may be configured for one port ("shop.example:8443") next to
// the site of the plain host name. The monitor cut its history keys at the
// first colon, so the two shared job output, and deleting or renaming the plain
// host took the other site's history with it.
func TestMonitorKeepsPortQualifiedDomainsApart(t *testing.T) {
	const plain, ported = "shop.example", "shop.example:8443"
	setup := func() *Monitor {
		m := NewMonitor(t.TempDir())
		m.RecordExecution(ExecutionRecord{Domain: plain, Command: "php a.php", Success: true, Output: "plain"})
		m.RecordExecution(ExecutionRecord{Domain: ported, Command: "php b.php x:y", Success: true, Output: "ported"})
		return m
	}
	check := func(t *testing.T, m *Monitor, domain, command string, want bool) {
		t.Helper()
		if got := m.GetStatus(domain, command) != nil; got != want {
			t.Errorf("history of %s %q present: EXPECTED: %v; ACTUAL: %v", domain, command, want, got)
		}
	}
	t.Run("status of one domain", func(t *testing.T) {
		for domain, output := range map[string]string{plain: "plain", ported: "ported"} {
			st := setup().GetDomainStatus(domain)
			if len(st) != 1 || st[0].LastRun.Output != output {
				t.Errorf("%s: EXPECTED: its own job only; ACTUAL: %+v", domain, st)
			}
		}
	})
	t.Run("status of all", func(t *testing.T) {
		got := map[string]string{}
		for _, st := range setup().GetAllStatus() {
			got[st.Domain] = st.Command
		}
		if len(got) != 2 || got[plain] != "php a.php" || got[ported] != "php b.php x:y" {
			t.Errorf("EXPECTED: both jobs under their own domain; ACTUAL: %v", got)
		}
	})
	t.Run("clear", func(t *testing.T) {
		m := setup()
		m.ClearDomain(plain)
		check(t, m, plain, "php a.php", false)
		check(t, m, ported, "php b.php x:y", true)
	})
	t.Run("rename", func(t *testing.T) {
		m := setup()
		m.RenameDomain(plain, "new.example")
		check(t, m, "new.example", "php a.php", true)
		check(t, m, ported, "php b.php x:y", true)
	})
	t.Run("running jobs", func(t *testing.T) {
		m := setup()
		run := &runEntry{domain: ported}
		key := m.jobKey(ported, "php b.php x:y")
		m.running[key] = run
		m.RenameDomain(plain, "new.example")
		m.ClearDomain(plain)
		if run.domain != ported || run.dropped || m.running[key] != run {
			t.Errorf("EXPECTED: the other site's run untouched; ACTUAL: %+v", *run)
		}
	})
}
