package admin

import (
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73613: a site with several upstreams was reported down when only its first
// app was not listening, although the proxy serves it from the next one.
func TestDomainHealthUsesNextAppUpstream(t *testing.T) {
	s, addr := appBackedHealthFixture(t, 200)
	probe := func(upstreams ...string) (string, string) {
		d := s.config.Domains[0]
		d.Proxy.Upstreams = nil
		for _, u := range upstreams {
			d.Proxy.Upstreams = append(d.Proxy.Upstreams, config.Upstream{Address: u, Weight: 1})
		}
		return s.appDomainHealthURL(d)
	}
	if url, msg := probe("apps://stopped", "apps://demo"); url != "http://"+addr+"/" || msg != "" {
		t.Errorf("second app up: %q, %q", url, msg)
	}
	if url, msg := probe("apps://stopped", "http://127.0.0.1:9"); url != "" || msg != "" {
		t.Errorf("another upstream left: %q, %q; want the site itself probed", url, msg)
	}
	if url, msg := probe("apps://stopped", "apps://gone"); url != "" || msg == "" {
		t.Errorf("no app up: %q, %q; want an error", url, msg)
	}
}
