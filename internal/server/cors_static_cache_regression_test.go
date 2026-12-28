package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73333: the CORS guard's "Vary: Origin" kept every response of the domain out
// of the cache, so turning CORS on silently turned caching off.
func TestF73333CORSDomainIsCached(t *testing.T) {
	run := func(cors config.CORSConfig) func(origin string) *httptest.ResponseRecorder {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "a.css"), []byte("body{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := New(&config.Config{
			Global: config.GlobalConfig{WorkerCount: "1", LogLevel: "error", LogFormat: "text",
				Cache: config.CacheConfig{Enabled: true, MemoryLimit: 8 << 20, DefaultTTL: 60}},
			Domains: []config.Domain{{Host: "c.test", Type: "static", Root: root, SSL: config.SSLConfig{Mode: "off"},
				Cache: config.DomainCache{Enabled: true, TTL: 60}, CORS: cors}},
		}, logger.New("error", "text"))
		t.Cleanup(func() { s.cancel() })
		return func(origin string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "/a.css", nil)
			req.Host = "c.test"
			if origin != "" {
				req.Header.Set("Origin", origin)
			}
			s.handleRequest(rec, req)
			return rec
		}
	}
	plain := run(config.CORSConfig{})
	plain("")
	if got := plain("").Header().Get("X-Cache"); got != "HIT" {
		t.Fatalf("control: X-Cache %q", got)
	}
	t.Log("CONTROL OK")

	get := run(config.CORSConfig{Enabled: true, AllowedOrigins: []string{"https://x.test", "https://y.test"}})
	get("https://x.test")
	for _, c := range []struct{ origin, allow string }{
		{"https://x.test", "https://x.test"}, {"https://y.test", "https://y.test"}, {"https://evil.test", ""}, {"", ""},
	} {
		h := get(c.origin).Header()
		if h.Get("X-Cache") != "HIT" {
			t.Errorf("origin %q: PROBLEM CONFIRMED EXPECTED: X-Cache HIT ACTUAL: %q", c.origin, h.Get("X-Cache"))
		}
		if got := strings.Join(h.Values("Access-Control-Allow-Origin"), ","); got != c.allow {
			t.Errorf("origin %q: Allow-Origin %q, want %q", c.origin, got, c.allow)
		}
		if got := strings.Join(h.Values("Vary"), ","); !strings.Contains(got, "Origin") {
			t.Errorf("origin %q: Vary %q lost Origin", c.origin, got)
		}
	}
}
