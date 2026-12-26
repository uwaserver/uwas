package server

import (
	"fmt"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73024: metrics and analytics cut the port off a configured host, so a site
// on "shop.test:8443" and the one on "shop.test", two tenants to the router,
// shared one entry and each owner saw the other's visitors and paths.
func TestSitesOnAPortHaveTheirOwnStats(t *testing.T) {
	d := config.Domain{Host: "shop.test", Root: t.TempDir(), Type: "static", SSL: config.SSLConfig{Mode: "off"}}
	s := auditServer(t, d, false)
	port := d
	port.Host, port.Root = "shop.test:8443", t.TempDir()
	stats := func() string {
		m, out := s.metrics.DomainStatsSnapshot(), ""
		for _, h := range []string{"shop.test", "shop.test:8443"} {
			views := int64(0)
			if snap := s.analytics.GetHost(h); snap != nil && snap.Host == h {
				views = snap.PageViews
			}
			out += fmt.Sprintf("%s=%d/%d ", h, m[h]["requests"], views)
		}
		return out
	}
	// Only the plain site: any port the client names is the same site.
	auditDo(s, "GET", "shop.test", "/a")
	auditDo(s, "GET", "shop.test:9000", "/a")
	if got := stats(); got[:len("shop.test=2/2")] != "shop.test=2/2" {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")

	cfg := &config.Config{Global: s.config.Global, Domains: []config.Domain{d, port}}
	s2 := New(cfg, s.logger)
	t.Cleanup(func() { s2.cancel(); s2.domainLogs.Close() })
	s = s2
	auditDo(s, "GET", "shop.test", "/a")
	for range 3 {
		auditDo(s, "GET", "shop.test:8443", "/b")
	}
	auditVerdict(t, "F73024", "shop.test=1/1 shop.test:8443=3/3 ", stats())

	// A click inside the port site is not a referral.
	s.analytics.RecordFull("Shop.test:8443", "/c", "203.0.113.9:4000", "https://shop.test:8443/b", "", 200, 1)
	if snap := s.analytics.GetHost("shop.test:8443"); snap.PageViews != 4 || len(snap.TopReferrers) != 0 {
		t.Errorf("own link counted as a referrer: %d views, %v", snap.PageViews, snap.TopReferrers)
	}

	// Deleting one site keeps the other's numbers.
	s.pruneDomainStats([]config.Domain{d})
	if got := stats(); got != "shop.test=1/1 shop.test:8443=0/0 " {
		t.Errorf("after removing the port site: %s", got)
	}
}
