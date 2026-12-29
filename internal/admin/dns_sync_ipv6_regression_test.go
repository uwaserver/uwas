package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/dnsmanager"
	"github.com/uwaserver/uwas/internal/serverip"
)

// F73533: when the IPv4-only lookup service did not answer, the next one told
// a dual-stack server its IPv6 address, and sync wrote that as an A record.
func TestDNSSyncWithIPv6Address(t *testing.T) {
	const v6 = "2001:db8::10"
	setAddr := func(ip string, local ...serverip.IPInfo) {
		oldIP, oldAll := dnsPublicIP, dnsLocalIPs
		t.Cleanup(func() { dnsPublicIP, dnsLocalIPs = oldIP, oldAll })
		dnsPublicIP = func() string { return ip }
		dnsLocalIPs = func() []serverip.IPInfo { return local }
	}
	for _, c := range []struct {
		name             string
		ip               string
		local            []serverip.IPInfo
		wantType, wantIP string
		wantA, wantAAAA  string
	}{
		{"control: IPv4", "203.0.113.10", nil, "A", "203.0.113.10", "203.0.113.10", "2001:db8::1"},
		{"IPv6 answer, public IPv4 on an interface", v6, []serverip.IPInfo{{IP: "10.0.0.5", Version: 4}, {IP: "203.0.113.10", Version: 4}},
			"A", "203.0.113.10", "203.0.113.10", "2001:db8::1"},
		{"IPv6 only", v6, []serverip.IPInfo{{IP: "10.0.0.5", Version: 4}, {IP: v6, Version: 6}}, "AAAA", v6, "198.51.100.9", v6},
		{"IPv6 already there, spelled out", "2001:db8::1", nil, "AAAA", "2001:db8::1", "198.51.100.9", "2001:0db8:0:0:0:0:0:1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			setAddr(c.ip, c.local...)
			p := newStubProvider()
			p.addZone("z1", "example.com")
			old6 := "2001:db8::1"
			if c.wantAAAA == "2001:0db8:0:0:0:0:0:1" {
				old6 = c.wantAAAA
			}
			p.CreateRecord("z1", dnsmanager.Record{Type: "A", Name: "example.com", Content: "198.51.100.9", TTL: 300})
			p.CreateRecord("z1", dnsmanager.Record{Type: "AAAA", Name: "example.com", Content: old6, TTL: 300})
			orig := testDNSProviderHook
			testDNSProviderHook = func() dnsmanager.Provider { return p }
			defer func() { testDNSProviderHook = orig }()
			rec := httptest.NewRecorder()
			testServer().mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/dns/example.com/sync", nil))
			var body struct{ IP, Type string }
			json.Unmarshal(rec.Body.Bytes(), &body)
			if rec.Code != 200 || body.IP != c.wantIP || body.Type != c.wantType {
				t.Errorf("answered %d %s", rec.Code, rec.Body)
			}
			recs, _ := p.ListRecords("z1")
			got := map[string]string{}
			for _, r := range recs {
				got[r.Type] += r.Content
			}
			if got["A"] != c.wantA || got["AAAA"] != c.wantAAAA {
				t.Errorf("records %v, want A %s and AAAA %s", got, c.wantA, c.wantAAAA)
			}
		})
	}
}
