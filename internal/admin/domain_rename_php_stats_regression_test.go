package admin

import (
	"net/http"
	"testing"

	"github.com/uwaserver/uwas/internal/analytics"
	"github.com/uwaserver/uwas/internal/bandwidth"
	"github.com/uwaserver/uwas/internal/config"
)

// F73846: the PHP worker of a renamed site is started under the new name before
// the rename is applied, and publishing its address applies the configuration:
// the counters under the old name were dropped before they were carried over,
// which also opened a site blocked at its limit.
func TestDomainRenameKeepsStatsOfRunningPHPSite(t *testing.T) {
	s, mgr, roots := renamePHPTestEnv(t, "old.test")
	s.config.Domains[0].Bandwidth = config.BandwidthConfig{Enabled: true, MonthlyLimit: 1000, Action: "block"}
	bw := bandwidth.NewManager(s.config.Domains)
	s.SetBandwidthManager(bw)
	views := analytics.New()
	s.SetAnalytics(views)
	// As internal/server wires them.
	s.SetOnDomainChange(func() {
		s.configMu.RLock()
		defer s.configMu.RUnlock()
		bw.UpdateDomains(s.config.Domains)
		hosts := make([]string, 0, len(s.config.Domains))
		for _, d := range s.config.Domains {
			hosts = append(hosts, d.Host)
		}
		views.RetainHosts(hosts)
	})
	if _, err := mgr.AssignDomainWithRoot("old.test", "8.3", roots["old.test"]); err != nil {
		t.Fatal(err)
	}
	if err := mgr.StartDomain("old.test"); err != nil {
		t.Fatal(err)
	}
	bw.Record("old.test", 1500)
	views.RecordFull("old.test", "/a", "192.0.2.1:1", "", "", 200, 10)
	if !bw.IsBlocked("old.test") || views.GetHost("old.test") == nil {
		t.Fatal("control: usage not recorded")
	}

	if code := renamePHPDo(s, http.MethodPut, "/api/v1/domains/old.test", `{"host":"new.test"}`); code != http.StatusOK {
		t.Fatalf("rename status %d", code)
	}
	if st := bw.GetStatus("new.test"); st == nil || st.MonthlyBytes != 1500 || !bw.IsBlocked("new.test") {
		t.Errorf("bandwidth after the rename: %+v", st)
	}
	if st := views.GetHost("new.test"); st == nil || st.PageViews != 1 {
		t.Errorf("statistics after the rename: %+v", st)
	}
}
