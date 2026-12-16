package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
)

// F72748: proxy must forward ctx.RemoteIP in X-Forwarded-For and X-Real-IP when set.
func TestProxyForwardsContextRemoteIP(t *testing.T) {
	var gotXFF, gotXRI string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXFF = r.Header.Get("X-Forwarded-For")
		gotXRI = r.Header.Get("X-Real-IP")
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	h := New(logger.New("error", "text"))
	dom := &config.Domain{
		Host:  "example.com",
		Proxy: config.ProxyConfig{AllowPrivateUpstreams: true},
	}
	pool := NewUpstreamPool([]UpstreamConfig{{Address: backend.Listener.Addr().String(), Weight: 1}})
	bal := NewBalancer("round_robin")

	req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	req.RemoteAddr = "10.0.0.1:12345"
	rec := httptest.NewRecorder()
	ctx := router.AcquireContext(rec, req)
	defer router.ReleaseContext(ctx)
	ctx.RemoteIP = "203.0.113.50"

	h.Serve(ctx, dom, pool, bal)
	if gotXFF != "203.0.113.50" || gotXRI != "203.0.113.50" {
		t.Fatalf("got X-Forwarded-For=%q X-Real-IP=%q, want 203.0.113.50", gotXFF, gotXRI)
	}
}
