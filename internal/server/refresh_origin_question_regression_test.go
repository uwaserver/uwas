package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F72981: the background refresh left out the domain's request_add /
// request_remove headers, all but the first line of a vary_by_headers header
// and the cache rule's cache_control. The origin answered another question and
// the answer replaced the page, or dropped it, for every visitor.
func TestRefreshAsksTheOriginTheSameQuestion(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ruled" {
			w.Header().Set("Cache-Control", "private")
		}
		fmt.Fprintf(w, "tenant=%s groups=%s", r.Header.Get("X-Tenant"), strings.Join(r.Header.Values("X-Group"), "+"))
	}))
	t.Cleanup(origin.Close)
	cfg := &config.Config{
		Global: config.GlobalConfig{WorkerCount: "1", LogLevel: "error", LogFormat: "text",
			Cache: config.CacheConfig{Enabled: true, MemoryLimit: config.ByteSize(8 << 20), VaryByHeaders: []string{"X-Group"},
				DefaultTTL: 1, GraceTTL: 60, StaleWhileRevalidate: true}},
		Domains: []config.Domain{{Host: "r.test", Type: "proxy", Root: t.TempDir(), SSL: config.SSLConfig{Mode: "off"},
			Headers: config.HeadersConfig{RequestAdd: map[string]string{"X-Tenant": "acme"}},
			Cache: config.DomainCache{Enabled: true, TTL: 1,
				Rules: []config.CacheRule{{Match: "/ruled", CacheControl: "public, max-age=1"}}},
			Proxy: config.ProxyConfig{AllowPrivateUpstreams: true, Upstreams: []config.Upstream{{Address: origin.URL, Weight: 1}}}}},
	}
	s := New(cfg, logger.New("error", "text"))
	t.Cleanup(s.cancel)
	get := func(path string) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "r.test"
		req.RemoteAddr = "203.0.113.9:4000"
		req.Header.Set("User-Agent", "uwas-test")
		req.Header["X-Group"] = []string{"a", "b"}
		s.handleRequest(rec, req)
		body, _ := io.ReadAll(rec.Result().Body)
		return rec.Header().Get("X-Cache") + " " + string(body)
	}
	const page = "tenant=acme groups=a+b"
	for _, p := range []string{"/", "/ruled"} {
		if got := get(p) + " " + get(p); got != " "+page+" HIT "+page {
			t.Fatalf("control: %s", got)
		}
	}
	t.Log("CONTROL OK")
	time.Sleep(1100 * time.Millisecond) // past the TTL, inside grace
	get("/")
	get("/ruled")
	for end := time.Now().Add(10 * time.Second); s.revalActive.Load() > 0 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	auditVerdict(t, "F72981", "HIT "+page+" | HIT "+page, get("/")+" | "+get("/ruled"))
}
