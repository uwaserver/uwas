package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73450: through the whole server, a visitor keeps the version of the first
// visit. Only canary visitors were given a cookie.
func TestCanaryVisitorKeepsVersion(t *testing.T) {
	backend := func(name string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(name)) }))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	s := auditServer(t, config.Domain{Host: "k.test", Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
		Proxy: config.ProxyConfig{AllowPrivateUpstreams: true,
			Upstreams: []config.Upstream{{Address: backend("primary"), Weight: 1}},
			Canary:    config.CanaryConfig{Enabled: true, Weight: 50, Upstreams: []config.Upstream{{Address: backend("canary"), Weight: 1}}}}}, false)
	seen := map[string]int{}
	for range 40 {
		var cookies []*http.Cookie
		first := ""
		for visit := range 8 {
			req := httptest.NewRequest("GET", "/", nil)
			req.Host = "k.test"
			req.RemoteAddr = "203.0.113.9:4000"
			for _, c := range cookies {
				req.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			s.handleRequest(rec, req)
			if got := rec.Result().Cookies(); len(got) > 0 {
				cookies = got
			}
			if visit == 0 {
				first = rec.Body.String()
				seen[first]++
			} else if rec.Body.String() != first {
				t.Fatalf("visitor moved from %q to %q on visit %d", first, rec.Body, visit+1)
			}
		}
	}
	if len(seen) != 2 || seen["primary"] == 0 || seen["canary"] == 0 {
		t.Fatalf("control: first visits = %v", seen)
	}
}
