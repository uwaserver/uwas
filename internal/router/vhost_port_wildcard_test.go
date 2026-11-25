package router

import (
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// Regression test for F70401: a port-qualified wildcard ("*.example.com:8443")
// was registered with its port inside the suffix and matched against the
// port-stripped request host, so it never matched and every request fell to
// the default domain as unconfigured.
func TestPortQualifiedWildcardMatches(t *testing.T) {
	D := func(host, root string) config.Domain { return config.Domain{Host: host, Root: root} }
	cases := []struct {
		name string
		doms []config.Domain
		host string
		want string
		cfg  bool
	}{
		{"own port", []config.Domain{D("fb.test", "FB"), D("*.wild.test:8443", "W")}, "a.wild.test:8443", "W", true},
		{"portless SNI lookup", []config.Domain{D("fb.test", "FB"), D("*.wild.test:8443", "W")}, "a.wild.test", "W", true},
		{"other port, derived", []config.Domain{D("fb.test", "FB"), D("*.wild.test:8443", "W")}, "a.wild.test:80", "W", true},
		{"unported wins other port", []config.Domain{D("fb.test", "FB"), D("*.wild.test:8443", "W"), D("*.wild.test", "U")}, "a.wild.test:80", "U", true},
		{"own port wins over unported", []config.Domain{D("fb.test", "FB"), D("*.wild.test", "U"), D("*.wild.test:8443", "W")}, "a.wild.test:8443", "W", true},
		{"two ports derived: first configured fwd", []config.Domain{D("fb.test", "FB"), D("*.wild.test:8443", "W"), D("*.wild.test:9443", "X")}, "a.wild.test:80", "W", true},
		{"two ports derived: first configured rev", []config.Domain{D("fb.test", "FB"), D("*.wild.test:9443", "X"), D("*.wild.test:8443", "W")}, "a.wild.test:80", "X", true},
		{"two ports own", []config.Domain{D("fb.test", "FB"), D("*.wild.test:8443", "W"), D("*.wild.test:9443", "X")}, "a.wild.test:9443", "X", true},
		{"apex not matched", []config.Domain{D("fb.test", "FB"), D("*.wild.test:8443", "W")}, "wild.test:8443", "FB", false},
	}
	for _, c := range cases {
		d, ok := NewVHostRouter(c.doms).LookupWithStatus(c.host)
		got := "<nil>"
		if d != nil {
			got = d.Root
		}
		if got != c.want || ok != c.cfg {
			t.Errorf("%s: %q -> %s/%v, want %s/%v", c.name, c.host, got, ok, c.want, c.cfg)
		}
	}
}
