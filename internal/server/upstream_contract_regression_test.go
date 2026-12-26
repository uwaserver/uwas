package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// F72980: headers.remove / response_remove were applied before the handler ran,
// so a header the upstream itself sent (X-Powered-By, Server) still reached the
// client on a proxied domain.
func TestResponseRemoveCoversUpstreamHeaders(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Powered-By", "PHP/7.4")
		w.Header().Set("Server", "nginx/1.2")
		w.Header().Set("X-Kept", "yes")
		io.WriteString(w, "ok")
	}))
	t.Cleanup(origin.Close)
	domain := func(cacheOn bool) config.Domain {
		return config.Domain{Host: "h.test", Root: t.TempDir(), Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
			Headers:   config.HeadersConfig{Remove: []string{"X-Powered-By"}, ResponseRemove: []string{"server"}},
			Cache:     config.DomainCache{Enabled: cacheOn, TTL: 60},
			Locations: []config.LocationConfig{{Match: "/loc/", ProxyPass: origin.URL}},
			Proxy:     config.ProxyConfig{AllowPrivateUpstreams: true, Upstreams: []config.Upstream{{Address: origin.URL, Weight: 1}}}}
	}
	show := func(s *Server, path string) string {
		h := auditDo(s, "GET", "h.test", path).Header()
		return fmt.Sprintf("%q %q %q", h.Get("X-Powered-By"), h.Get("Server"), h.Get("X-Kept"))
	}
	s, cached := auditServer(t, domain(false), false), auditServer(t, domain(true), true)
	const want = `"" "" "yes"`
	if got := show(s, "/loc/x"); got != want {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	auditVerdict(t, "F72980", want+" | "+want+" | "+want, show(s, "/")+" | "+show(cached, "/")+" | "+show(cached, "/"))
}

// F72982: HTTP/3 was started only by Start, so a server whose first SSL domain
// arrived while running opened HTTPS without it until the next restart.
func TestHTTP3StartsWithFirstSSLDomainAtRuntime(t *testing.T) {
	state := func(enabled bool) string {
		d := config.Domain{Host: "ssl.test", Root: t.TempDir(), Type: "static", SSL: config.SSLConfig{Mode: "manual"}}
		s := auditServer(t, d, false)
		s.config.Global.HTTPSListen = "127.0.0.1:0"
		s.config.Global.HTTP3Enabled = enabled
		s.startTLSFor([]config.Domain{d})
		s.startTLSFor([]config.Domain{d})
		out := fmt.Sprintf("https=%v h3=%v", s.hasHTTPS(), s.altSvcHeader() != "")
		if s.httpsSrv != nil {
			s.httpsSrv.Close()
		}
		if s.h3srv != nil {
			s.h3srv.Close()
		}
		return out
	}
	if got := state(false); got != "https=true h3=false" {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	auditVerdict(t, "F72982", "https=true h3=true", state(true))
}

// F72984: with proxy.grpc on, requests reach a cleartext upstream over
// unencrypted HTTP/2, but the health probe spoke HTTP/1.1: an HTTP/2-only
// backend that served every request was taken out of rotation.
func TestHealthProbeSpeaksHTTP2ToGRPCUpstream(t *testing.T) {
	probed := make(chan struct{}, 100)
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			select {
			case probed <- struct{}{}:
			default:
			}
		}
		io.WriteString(w, r.Proto)
	}))
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	origin.Config.Protocols = &protos
	origin.Start()
	t.Cleanup(origin.Close)
	s := auditServer(t, config.Domain{Host: "g.test", Root: t.TempDir(), Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
		Proxy: config.ProxyConfig{AllowPrivateUpstreams: true, GRPC: true, Upstreams: []config.Upstream{{Address: origin.URL, Weight: 1}},
			HealthCheck: config.HealthCheckConfig{Path: "/healthz", Interval: config.Duration{Duration: 50 * time.Millisecond}, Threshold: 1}}}, false)
	if got := auditDo(s, "GET", "g.test", "/").Body.String(); got != "HTTP/2.0" {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK")
	// Done after two answered probes, or when the backend is marked down.
	pool, _, _, _, _ := s.proxyRouteFor("g.test")
	end := time.Now().Add(15 * time.Second)
	for n := 0; n < 2 && pool.All()[0].IsHealthy() && time.Now().Before(end); {
		select {
		case <-probed:
			n++
		case <-time.After(10 * time.Millisecond):
		}
	}
	rec := auditDo(s, "GET", "g.test", "/")
	auditVerdict(t, "F72984", "healthy=true 200", fmt.Sprintf("healthy=%v %d", pool.All()[0].IsHealthy(), rec.Code))
}
