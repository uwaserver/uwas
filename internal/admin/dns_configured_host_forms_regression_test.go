package admin

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/dnsmanager"
)

// punycodeProvider knows its zone by the ASCII name only, as the DNS providers
// do: names in their APIs are punycode and carry no port.
type punycodeProvider struct{ *stubProvider }

func (p punycodeProvider) FindZoneByDomain(domain string) (*dnsmanager.Zone, error) {
	if domain == "xn--bcher-kva.example" || strings.HasSuffix(domain, ".xn--bcher-kva.example") {
		return p.stubProvider.FindZoneByDomain("xn--bcher-kva.example")
	}
	return nil, errNotFound
}

// F73165: for a domain configured as an international name or with a port, the
// DNS page asked the provider for that spelling and answered "zone not found".
func TestDNSPageUsesTheDNSNameOfADomain(t *testing.T) {
	p := newStubProvider()
	p.addZone("z1", "xn--bcher-kva.example")
	orig := testDNSProviderHook
	testDNSProviderHook = func() dnsmanager.Provider { return punycodeProvider{p} }
	defer func() { testDNSProviderHook = orig }()
	fakeExternalHost(t, "api.ipify.org:443", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("203.0.113.10"))
	}))
	s := testServer()
	do := func(method, host, rest, body string) int {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/dns/"+url.PathEscape(host)+rest, strings.NewReader(body)))
		return rec.Code
	}
	const a = `{"type":"TXT","name":"xn--bcher-kva.example","content":"v"}`
	if c := do("GET", "xn--bcher-kva.example", "/records", ""); c != 200 {
		t.Fatalf("control: the ASCII name: %d", c)
	}
	if c := do("GET", "other.example", "/records", ""); c != 404 {
		t.Fatalf("control: a foreign name: %d", c)
	}
	t.Log("CONTROL OK")
	for _, host := range []string{"bücher.example", "www.Bücher.example", "xn--bcher-kva.example:8443", "bücher.example:8443"} {
		got := []int{
			do("GET", host, "/records", ""),
			do("POST", host, "/records", a),
			do("PUT", host, "/records/rec-1", a),
			do("DELETE", host, "/records/rec-1", ""),
			do("POST", host, "/sync", ""),
		}
		t.Logf("%s EXPECTED: 200 for list, create, update, delete, sync\nACTUAL: %v", host, got)
		for _, c := range got {
			if c != 200 {
				t.Errorf("PROBLEM CONFIRMED: %s", host)
				break
			}
		}
	}
	names := map[string]int{}
	recs, _ := p.ListRecords("z1")
	for _, r := range recs {
		if r.Type == "A" {
			names[r.Name]++
		}
	}
	t.Logf("EXPECTED: one A record per name, in ASCII without a port\nACTUAL: %v", names)
	if len(names) != 2 || names["xn--bcher-kva.example"] != 1 || names["www.xn--bcher-kva.example"] != 1 {
		t.Error("PROBLEM CONFIRMED: sync wrote other names")
	}
	if !t.Failed() {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}

// F73167: the audit log is documented to hold all admin actions, but changes to
// DNS records were not in it.
func TestDNSChangesAreAudited(t *testing.T) {
	p := newStubProvider()
	p.addZone("z1", "example.com")
	defer setDNSProviderHook(p)()
	fakeExternalHost(t, "api.ipify.org:443", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("203.0.113.10"))
	}))
	s := testServer()
	s.recordAuditR(nil, "control", "x", true)
	audited := func(action string) (n int) {
		for _, e := range s.auditBuf.Snapshot() {
			if e.Action == action && e.Success {
				n++
			}
		}
		return n
	}
	if audited("control") != 1 {
		t.Fatal("control: audit entries are not readable")
	}
	t.Log("CONTROL OK")
	const body = `{"type":"A","name":"example.com","content":"203.0.113.1"}`
	for _, c := range []struct{ method, path, body, action string }{
		{"POST", "/records", body, "dns.create"},
		{"PUT", "/records/rec-1", body, "dns.update"},
		{"DELETE", "/records/rec-1", "", "dns.delete"},
		{"POST", "/sync", "", "dns.sync"},
	} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest(c.method, "/api/v1/dns/example.com"+c.path, strings.NewReader(c.body)))
		if rec.Code != 200 {
			t.Fatalf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
		if n := audited(c.action); n != 1 {
			t.Errorf("EXPECTED: one successful %s entry\nACTUAL: %d\nPROBLEM CONFIRMED", c.action, n)
		}
	}
	if !t.Failed() {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}
