package dnschecker

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
)

// F73145: the DNS page checks a domain as it is written in the config. An IDN
// or host:port spelling, both of which the server serves, is not a name the
// resolver accepts, so a working domain was reported as having no DNS.
func TestCheckConfiguredHostForms(t *testing.T) {
	// The real resolver refuses these names before it sends a query.
	var dialed atomic.Bool // A and AAAA are dialled concurrently
	res := &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		dialed.Store(true)
		return nil, errors.New("no network in tests")
	}}
	for name, want := range map[string]bool{"xn--bcher-kva.example": true, "bücher.example": false, "example.com:8443": false} {
		dialed.Store(false)
		_, _ = res.LookupHost(context.Background(), name)
		if dialed.Load() != want {
			t.Fatalf("control: resolver queried for %q = %v, want %v", name, dialed.Load(), want)
		}
	}
	t.Log("CONTROL OK: the resolver sends a query for the ASCII name only")

	oh, oc, om, on, ox, oi := lookupHost, lookupCNAME, lookupMX, lookupNS, lookupTXT, interfaceAddrs
	t.Cleanup(func() {
		lookupHost, lookupCNAME, lookupMX, lookupNS, lookupTXT, interfaceAddrs = oh, oc, om, on, ox, oi
	})
	var asked []string
	interfaceAddrs = func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("203.0.113.7"), Mask: net.CIDRMask(24, 32)}}, nil
	}
	known := map[string]bool{"xn--bcher-kva.example": true, "example.com": true}
	lookupHost = func(h string) ([]string, error) {
		asked = append(asked, h)
		if !known[h] {
			return nil, &net.DNSError{Err: "no such host", Name: h, IsNotFound: true}
		}
		return []string{"203.0.113.7"}, nil
	}
	lookupCNAME = func(h string) (string, error) { asked = append(asked, h); return h + ".", nil }
	lookupMX = func(h string) ([]*net.MX, error) { asked = append(asked, h); return nil, nil }
	lookupNS = func(h string) ([]*net.NS, error) { asked = append(asked, h); return nil, nil }
	lookupTXT = func(_ context.Context, h string) ([]string, error) { return nil, nil }

	for in, want := range map[string]string{
		"example.com":         "example.com",
		"bücher.example":      "xn--bcher-kva.example",
		"example.com:8443":    "example.com",
		"bücher.example:8443": "xn--bcher-kva.example",
	} {
		asked = nil
		r := Check(in)
		t.Logf("EXPECTED: %s: points here, looked up as %s", in, want)
		t.Logf("ACTUAL:   %s: points_here=%v error=%q", in, r.PointsHere, r.Error)
		if !r.PointsHere || r.Error != "" || r.CNAME != "" {
			t.Errorf("PROBLEM CONFIRMED: Check(%q) = %+v", in, r)
		}
		if r.Domain != in {
			t.Errorf("Check(%q).Domain = %q, want the name as asked", in, r.Domain)
		}
		for _, a := range asked {
			if a != want {
				t.Errorf("Check(%q) looked up %q, want %q", in, a, want)
			}
		}
	}
}
