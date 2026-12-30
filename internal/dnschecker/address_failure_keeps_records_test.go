package dnschecker

// F71300: a failing A/AAAA lookup (no address record yet, or a CNAME to a name
// that does not resolve) ended Check before the CNAME/MX/NS/TXT lookups, so the
// dashboard showed "No DNS records found" for a domain that had them.

import (
	"context"
	"net"
	"testing"
)

func TestCheckAddressFailureStillReportsOtherRecords(t *testing.T) {
	saveAndRestore(t)
	interfaceAddrs = func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("203.0.113.10"), Mask: net.CIDRMask(24, 32)}}, nil
	}
	lookupHost = func(string) ([]string, error) {
		return nil, &net.DNSError{Err: "no such host", Name: "shop.example.com", IsNotFound: true}
	}
	lookupCNAME = func(string) (string, error) { return "target.broken-cdn.example.", nil }
	lookupMX = func(string) ([]*net.MX, error) { return []*net.MX{{Host: "mx1.example.net.", Pref: 10}}, nil }
	lookupNS = func(string) ([]*net.NS, error) { return []*net.NS{{Host: "ana.ns.cloudflare.com."}}, nil }
	lookupTXT = func(_ context.Context, _ string) ([]string, error) { return []string{"v=spf1 -all"}, nil }

	r := Check("shop.example.com")
	if r.Error == "" || r.PointsHere || len(r.A)+len(r.AAAA) != 0 {
		t.Fatalf("address failure not reported as such: %+v", r)
	}
	if r.CNAME != "target.broken-cdn.example" {
		t.Errorf("CNAME = %q, want target.broken-cdn.example", r.CNAME)
	}
	if len(r.MX) != 1 || r.MX[0] != "mx1.example.net (priority 10)" {
		t.Errorf("MX = %v", r.MX)
	}
	if len(r.NS) != 1 || r.NS[0] != "ana.ns.cloudflare.com" {
		t.Errorf("NS = %v", r.NS)
	}
	if len(r.TXT) != 1 {
		t.Errorf("TXT = %v", r.TXT)
	}
}
