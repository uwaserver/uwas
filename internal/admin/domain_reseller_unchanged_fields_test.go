package admin

import (
	"net/http"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
)

// F73354: the panel's edit form sends the whole domain, its unchanged type
// included, and the update refused the field by name: a reseller could not
// save any change to a domain from the Domains page.
func TestF73354ResellerKeepsUnchangedFields(t *testing.T) {
	proxy := config.ProxyConfig{Upstreams: []config.Upstream{{Address: "http://127.0.0.1:3000", Weight: 1}}, Algorithm: "round-robin"}
	put := func(host, body string) (int, config.Domain) {
		e := newHostConflictEnv(t, []config.Domain{
			{Host: "a.com", Type: "static", IP: "10.0.0.5"},
			{Host: "p.com", Type: "proxy", Proxy: proxy},
		})
		code := e.do(http.MethodPut, "/api/v1/domains/"+host, body, auth.RoleReseller, "a.com", "p.com")
		for _, d := range e.s.config.Domains {
			if d.Host == host {
				return code, d
			}
		}
		t.Fatalf("%s is gone", host)
		return 0, config.Domain{}
	}
	for _, c := range []struct {
		name, host, body string
		want             int
	}{
		{"control: without the field", "a.com", `{"canonical_host":"www"}`, 200},
		{"same type", "a.com", `{"host":"a.com","type":"static","canonical_host":"www"}`, 200},
		{"same address", "a.com", `{"ip":"10.0.0.5","canonical_host":"www"}`, 200},
		{"same proxy", "p.com", `{"type":"proxy","proxy":{"upstreams":[{"address":"http://127.0.0.1:3000","weight":1}],"algorithm":"round-robin","websocket":false},"canonical_host":"www"}`, 200},
		{"control: other type", "a.com", `{"type":"php","canonical_host":"www"}`, 403},
		{"control: other address", "a.com", `{"ip":"10.0.0.6","canonical_host":"www"}`, 403},
		{"control: address removed", "a.com", `{"ip":"","canonical_host":"www"}`, 403},
		{"control: other upstream", "p.com", `{"proxy":{"upstreams":[{"address":"http://127.0.0.1:1","weight":1}],"algorithm":"round-robin"},"canonical_host":"www"}`, 403},
		{"control: redirect added", "a.com", `{"redirect":{"target":"https://x.example"},"canonical_host":"www"}`, 403},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, d := put(c.host, c.body)
			if code != c.want {
				t.Fatalf("status = %d, want %d", code, c.want)
			}
			if saved := d.CanonicalHost == "www"; saved != (c.want == 200) {
				t.Errorf("canonical_host = %q after status %d", d.CanonicalHost, code)
			}
			if d.Redirect.Target != "" || (d.Host == "a.com" && (d.Type != "static" || d.IP != "10.0.0.5")) ||
				(d.Host == "p.com" && (len(d.Proxy.Upstreams) != 1 || d.Proxy.Upstreams[0].Address != "http://127.0.0.1:3000")) {
				t.Errorf("a protected field changed: %+v", d)
			}
		})
	}
}
