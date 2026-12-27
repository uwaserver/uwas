package admin

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
)

// F73165: DNS has no ports, so "example.com:8443" is managed under example.com.
// That must not give the user of the one access to the records of the other when
// it is somebody else's site.
func TestDNSAccessOfPortDomainStopsAtForeignSite(t *testing.T) {
	p := newStubProvider()
	p.addZone("z1", "example.com")
	p.addZone("z2", "own.example")
	defer setDNSProviderHook(p)()
	s := testServer()
	mgr, err := auth.NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	s.authMgr = mgr
	s.config.Domains = []config.Domain{
		{Host: "example.com:8443"}, {Host: "example.com"},
		{Host: "own.example:8443"},
		{Host: "alias.example:8443"}, {Host: "main.example", Aliases: []string{"alias.example"}},
	}
	p.addZone("z3", "alias.example")
	code := func(method, host, rest, body string, domains ...string) int {
		r := httptest.NewRequest(method, "/api/v1/dns/"+url.PathEscape(host)+rest, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), &auth.User{Username: "u", Role: auth.RoleReseller, Domains: domains, Enabled: true}))
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		return w.Code
	}
	if c := code("GET", "own.example:8443", "/records", "", "own.example:8443"); c != 200 {
		t.Fatalf("control: a name nobody else uses: %d", c)
	}
	if c := code("GET", "example.com:8443", "/records", "", "example.com:8443", "example.com"); c != 200 {
		t.Fatalf("control: the user of both sites: %d", c)
	}
	t.Log("CONTROL OK")
	const a = `{"type":"A","name":"example.com","content":"203.0.113.1"}`
	for _, c := range []struct{ method, host, rest, body string }{
		{"GET", "example.com:8443", "/records", ""},
		{"POST", "example.com:8443", "/records", a},
		{"PUT", "example.com:8443", "/records/rec-1", a},
		{"DELETE", "example.com:8443", "/records/rec-1", ""},
		{"POST", "example.com:8443", "/sync", ""},
		{"GET", "alias.example:8443", "/records", ""},
	} {
		if got := code(c.method, c.host, c.rest, c.body, c.host); got != 403 {
			t.Errorf("%s %s%s\nEXPECTED: 403\nACTUAL: %d\nPROBLEM CONFIRMED", c.method, c.host, c.rest, got)
		}
	}
}
