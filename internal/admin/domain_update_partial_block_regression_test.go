package admin

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
)

// F73840: a proxy block without upstreams, or a redirect block without target,
// was answered 200 and dropped.
func TestDomainUpdateAppliesPartialProxyAndRedirect(t *testing.T) {
	proxied := func() config.Domain {
		d := config.Domain{Host: "a.com", Type: "proxy"}
		d.Proxy.Upstreams = []config.Upstream{{Address: "203.0.113.5:8080", Weight: 3}}
		d.Proxy.Algorithm = "least-conn"
		d.Proxy.MaxRetries = 2
		d.Proxy.WebSocket = true
		d.Proxy.HealthCheck = config.HealthCheckConfig{Path: "/h", Interval: config.Duration{Duration: 1500 * time.Millisecond}, Threshold: 4}
		d.Proxy.Timeouts.Read = config.Duration{Duration: 90 * time.Second}
		d.Proxy.CircuitBreaker = config.CircuitConfig{Threshold: 7, Timeout: config.Duration{Duration: time.Minute}}
		d.Proxy.Sticky = config.StickyConfig{Type: "cookie", CookieName: "node", TTL: 60}
		d.Proxy.Canary = config.CanaryConfig{Weight: 10, Upstreams: []config.Upstream{{Address: "203.0.113.9:80", Weight: 1}}}
		return d
	}
	put := func(t *testing.T, d config.Domain, body string, want int) config.Domain {
		t.Helper()
		e := newHostConflictEnv(t, []config.Domain{d})
		if code := e.do(http.MethodPut, "/api/v1/domains/a.com", body, auth.RoleAdmin); code != want {
			t.Fatalf("%s: status %d, want %d", body, code, want)
		}
		e.s.configMu.RLock()
		defer e.s.configMu.RUnlock()
		return e.s.config.Domains[0]
	}

	// Control: a block with upstreams replaces the stored one.
	got := put(t, proxied(), `{"proxy":{"upstreams":[{"address":"203.0.113.6:80","weight":1}]}}`, http.StatusOK).Proxy
	if len(got.Upstreams) != 1 || got.Upstreams[0].Address != "203.0.113.6:80" || got.MaxRetries != 0 {
		t.Fatalf("control: %+v", got)
	}

	got = put(t, proxied(), `{"proxy":{"algorithm":"ip-hash","websocket":false,"health_check":{"path":"/up"}}}`, http.StatusOK).Proxy
	if got.Algorithm != "ip-hash" || got.WebSocket || got.HealthCheck.Path != "/up" {
		t.Errorf("proxy settings answered 200 but not stored: %+v", got)
	}
	want := proxied().Proxy
	want.Algorithm, want.WebSocket, want.HealthCheck.Path = "ip-hash", false, "/up"
	if !reflect.DeepEqual(got, want) {
		t.Errorf("settings that were not sent changed:\n got %+v\nwant %+v", got, want)
	}
	got = put(t, proxied(), `{"Proxy":{"Max_Retries":5}}`, http.StatusOK).Proxy
	if got.MaxRetries != 5 || len(got.Upstreams) != 1 {
		t.Errorf("keys in another case: %+v", got)
	}
	for _, body := range []string{`{"proxy":{}}`, `{"proxy":null}`} {
		if got = put(t, proxied(), body, http.StatusOK).Proxy; len(got.Upstreams) != 1 || got.MaxRetries != 2 {
			t.Errorf("%s changed the block: %+v", body, got)
		}
	}
	// A proxy site needs an upstream: taking the last one away is refused, not ignored.
	got = put(t, proxied(), `{"proxy":{"upstreams":[]}}`, http.StatusBadRequest).Proxy
	if len(got.Upstreams) != 1 {
		t.Errorf("a refused update changed the domain: %+v", got)
	}

	redirect := config.Domain{Host: "a.com", Type: "redirect"}
	redirect.Redirect = config.RedirectConfig{Target: "https://new.example.com", Status: 301, PreservePath: true}
	r := put(t, redirect, `{"redirect":{"status":308}}`, http.StatusOK).Redirect
	if r != (config.RedirectConfig{Target: "https://new.example.com", Status: 308, PreservePath: true}) {
		t.Errorf("redirect status answered 200 but not stored: %+v", r)
	}
	r = put(t, redirect, `{"redirect":{"preserve_path":false}}`, http.StatusOK).Redirect
	if r.PreservePath || r.Target == "" {
		t.Errorf("preserve_path answered 200 but not stored: %+v", r)
	}
	r = put(t, redirect, `{"redirect":{"target":""}}`, http.StatusBadRequest).Redirect
	if r.Target == "" {
		t.Error("a refused update changed the redirect")
	}
}
