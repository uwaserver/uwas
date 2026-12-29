package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73230: a rewriting .htaccess rule always ended the pass, so the rules it was
// chained to with [C] never ran. Apache hands the rewritten path to the next
// rule of the chain (mod_rewrite, "C|chain").
func TestHtaccessChainContinuesAfterRewrite(t *testing.T) {
	get := htaccessPHPSite(t, map[string]string{
		".htaccess": "RewriteEngine On\n" +
			"RewriteRule ^plain/(.*)$ one.php [L]\n" +
			"RewriteRule ^shop/(.*)$ catalog/$1 [C]\n" +
			"RewriteRule ^catalog/(.*)$ two.php?item=$1 [L]\n" +
			"RewriteRule ^zzz$ catalog/x [C]\n" +
			"RewriteRule ^never$ three.php [L]\n" +
			"RewriteRule ^guard/(.*)$ private/$1 [C]\n" +
			"RewriteRule ^private/ - [F]\n" +
			"RewriteRule ^loop/(.*)$ loop/a/$1 [C]\n" +
			"RewriteRule ^nomatch$ - [L]\n",
		"loop/a/f.txt": "once",
		"one.php":      "x", "two.php": "x", "three.php": "x", "private/a.txt": "secret",
	}, nil)
	if got := get("/plain/a").Body.String(); got != "ran /one.php" {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK")
	bad := false
	if got := get("/shop/a").Body.String(); got != "ran /two.php" {
		bad = true
		t.Errorf("chain: EXPECTED: %q ACTUAL: %q", "ran /two.php", got)
	}
	if rec := get("/guard/a.txt"); rec.Code != http.StatusForbidden {
		bad = true
		t.Errorf("chained [F]: EXPECTED: 403 ACTUAL: %d %q", rec.Code, rec.Body.String())
	}
	// A chain whose first rule does not match is skipped as a whole.
	if rec := get("/never"); strings.Contains(rec.Body.String(), "three") {
		t.Errorf("rule ran without the chain's first rule: %q", rec.Body.String())
	}
	// The rest of a chain not matching must not send the path round again.
	if got := get("/loop/f.txt").Body.String(); got != "once" {
		t.Errorf("chain without a matching second rule: %q", got)
	}
	if bad {
		t.Log("PROBLEM CONFIRMED")
	} else {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}

// F73231: only the WebP/AVIF answer named Accept in Vary. The original sent to a
// client without WebP support did not, so the server cache (and any shared cache)
// kept it for everyone; and "photo.JPG" was never optimised.
func TestImageVariantNegotiation(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"photo.jpg": "jpeg", "photo.jpg.webp": "webp", "CAM.JPG": "jpeg", "CAM.JPG.webp": "webp", "single.jpg": "jpeg",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The map is written in random order: a variant written first can be older
	// than its original, and is then rightly not offered.
	now := time.Now()
	for _, name := range []string{"photo.jpg", "photo.jpg.webp", "CAM.JPG", "CAM.JPG.webp"} {
		if err := os.Chtimes(filepath.Join(root, name), now, now); err != nil {
			t.Fatal(err)
		}
	}
	d := config.Domain{Host: "i.test", Type: "static", Root: root, SSL: config.SSLConfig{Mode: "off"},
		Cache:             config.DomainCache{Enabled: true, TTL: 60},
		ImageOptimization: config.ImageOptimizationConfig{Enabled: true, Formats: []string{"webp"}}}
	s := New(&config.Config{
		Global: config.GlobalConfig{WorkerCount: "1", LogLevel: "error", LogFormat: "text",
			Cache: config.CacheConfig{Enabled: true, MemoryLimit: 1 << 20, DefaultTTL: 60}},
		Domains: []config.Domain{d},
	}, logger.New("error", "text"))
	t.Cleanup(func() { s.cancel() })
	get := func(path, accept string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "i.test"
		req.Header.Set("Accept", accept)
		s.handleRequest(rec, req)
		return rec
	}
	hasAccept := func(rec *httptest.ResponseRecorder) bool {
		for _, v := range rec.Header().Values("Vary") {
			for _, n := range strings.Split(v, ",") {
				if strings.EqualFold(strings.TrimSpace(n), "Accept") {
					return true
				}
			}
		}
		return false
	}
	// A variant older than its original is not offered, so nothing varies.
	old := time.Now().Add(-time.Hour)
	for name, body := range map[string]string{"stale.jpg": "jpeg", "stale.jpg.webp": "webp"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(filepath.Join(root, "stale.jpg.webp"), old, old); err != nil {
		t.Fatal(err)
	}
	if rec := get("/stale.jpg", "image/webp"); rec.Body.String() != "jpeg" || hasAccept(rec) {
		t.Fatalf("stale variant: %q Vary %q", rec.Body.String(), rec.Header().Values("Vary"))
	}
	get("/single.jpg", "*/*")
	if rec := get("/single.jpg", "*/*"); rec.Header().Get("X-Cache") != "HIT" || hasAccept(rec) {
		t.Fatalf("control: an image without variants stays cacheable: X-Cache %q Vary %q", rec.Header().Get("X-Cache"), rec.Header().Values("Vary"))
	}
	t.Log("CONTROL OK")
	bad := false
	first := get("/photo.jpg", "*/*")
	if first.Body.String() != "jpeg" {
		t.Fatalf("original: %q", first.Body.String())
	}
	if !hasAccept(first) {
		bad = true
		t.Errorf("original: EXPECTED: Vary names Accept ACTUAL: %q", first.Header().Values("Vary"))
	}
	if got := get("/photo.jpg", "image/webp,*/*").Body.String(); got != "webp" {
		bad = true
		t.Errorf("browser with WebP after another client: EXPECTED: webp ACTUAL: %s", got)
	}
	if got := get("/CAM.JPG", "image/webp,*/*").Body.String(); got != "webp" {
		bad = true
		t.Errorf("upper-case extension: EXPECTED: webp ACTUAL: %s", got)
	}
	if bad {
		t.Log("PROBLEM CONFIRMED")
	} else {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}

// F73232: a location proxy_pass added Go's own User-Agent to a request that
// carried none.
func TestLocationProxyAddsNoUserAgent(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, ok := r.Header["User-Agent"]
		if !ok {
			v = []string{"(none)"}
		}
		io.WriteString(w, strings.Join(v, ","))
	}))
	defer up.Close()
	s := newDispatchTestServer(t, []config.Domain{{Host: "u.test", Type: "static", Root: t.TempDir(), SSL: config.SSLConfig{Mode: "off"},
		Proxy:     config.ProxyConfig{AllowPrivateUpstreams: true},
		Locations: []config.LocationConfig{{Match: "/api/", ProxyPass: up.URL}}}})
	get := func(ua string) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/x", nil)
		req.Host = "u.test"
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		s.handleRequest(rec, req)
		return rec.Body.String()
	}
	if got := get("curl/8"); got != "curl/8" {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK")
	if got := get(""); got != "(none)" {
		t.Errorf("EXPECTED: (none) ACTUAL: %s\nPROBLEM CONFIRMED", got)
	} else {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}
