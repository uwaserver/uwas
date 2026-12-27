package server

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	proxyhandler "github.com/uwaserver/uwas/internal/handler/proxy"
)

// F73198: the domain's health check only probed the primary upstreams, so the
// documented fallback to them when no canary backend is healthy never happened:
// a canary release that was down kept failing its share of the visitors.
func TestCanaryBackendsAreHealthChecked(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer good.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + ln.Addr().String()
	ln.Close()
	d := config.Domain{Host: "k.test", Root: t.TempDir(), Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
		Proxy: config.ProxyConfig{AllowPrivateUpstreams: true,
			Upstreams:   []config.Upstream{{Address: good.URL, Weight: 1}, {Address: dead, Weight: 1}},
			HealthCheck: config.HealthCheckConfig{Path: "/", Interval: config.Duration{Duration: 20 * time.Millisecond}, Threshold: 1},
			Canary:      config.CanaryConfig{Enabled: true, Weight: 100, Upstreams: []config.Upstream{{Address: dead, Weight: 1}}}}}
	for _, how := range []string{"start", "reload"} {
		s := auditServer(t, d, false)
		if how == "reload" {
			s.rebuildProxyPools([]config.Domain{d})
		}
		pool, _, _, _, canary := s.proxyRouteFor("k.test")
		wait := func(p *proxyhandler.UpstreamPool, healthy int) bool {
			for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				if len(p.Healthy()) == healthy {
					return true
				}
			}
			return false
		}
		if !wait(pool, 1) {
			t.Fatalf("control: the dead primary was not marked unhealthy after %s", how)
		}
		t.Log("CONTROL OK")
		wait(canary.CanaryPool(), 0)
		auditVerdict(t, "F73198", how+" 200", fmt.Sprintf("%s %d", how, auditDo(s, "GET", "k.test", "/").Code))
	}
}
