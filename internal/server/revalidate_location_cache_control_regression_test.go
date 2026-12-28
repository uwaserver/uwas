package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73334: a background refresh stored the page without the cache_control of its
// location, and from then on visitors got the built-in browser cache value.
func TestF73334RefreshKeepsLocationCacheControl(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "p.html"), []byte("page"), 0o644); err != nil {
		t.Fatal(err)
	}
	const want = "public, max-age=77"
	s := New(&config.Config{
		Global: config.GlobalConfig{WorkerCount: "1", LogLevel: "error", LogFormat: "text",
			Cache: config.CacheConfig{Enabled: true, MemoryLimit: 8 << 20, DefaultTTL: 1, GraceTTL: 60, StaleWhileRevalidate: true}},
		Domains: []config.Domain{{Host: "l.test", Type: "static", Root: root, SSL: config.SSLConfig{Mode: "off"},
			Cache:        config.DomainCache{Enabled: true, TTL: 1},
			BrowserCache: config.BrowserCache{HTML: config.DefaultBrowserCacheHTML},
			Locations:    []config.LocationConfig{{Match: "/p.html", CacheControl: want}}}},
	}, logger.New("error", "text"))
	t.Cleanup(func() { s.cancel() })
	get := func() (status, cc string) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/p.html", nil)
		req.Host = "l.test"
		s.handleRequest(rec, req)
		return rec.Header().Get("X-Cache"), rec.Header().Get("Cache-Control")
	}
	get()
	if st, cc := get(); st != "HIT" || cc != want {
		t.Fatalf("control: %s %q", st, cc)
	}
	t.Log("CONTROL OK")
	time.Sleep(1100 * time.Millisecond)
	if st, cc := get(); st != "STALE" || cc != want {
		t.Fatalf("control: %s %q", st, cc)
	}
	var cc string
	waitFor(t, "the refreshed entry", func() bool {
		var st string
		st, cc = get()
		return st == "HIT"
	})
	if cc != want {
		t.Errorf("PROBLEM CONFIRMED EXPECTED: %q ACTUAL: %q", want, cc)
	}
}
