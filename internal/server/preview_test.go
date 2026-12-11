package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/preview"
)

// #124: a preview link serves its domain's site on a temporary hostname, with
// the real origin rewritten to the preview one, without touching the real
// site's cache and without falling through to another site.
func TestWebsitePreviewServesDomainSite(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen["xfh"] = r.Header.Get("X-Forwarded-Host")
		seen["xfp"] = r.Header.Get("X-Forwarded-Proto")
		seen["ae"] = r.Header.Get("Accept-Encoding")
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			seen["body"] = string(b)
		}
		mu.Unlock()
		switch r.URL.Path {
		case "/login":
			http.SetCookie(w, &http.Cookie{Name: "sess", Value: "1", Domain: "shop.example.com", Secure: true, HttpOnly: true})
			http.Redirect(w, r, "https://shop.example.com/wp-admin/", http.StatusFound)
		case "/a.css":
			w.Header().Set("Content-Type", "text/css")
			w.Header().Set("Cache-Control", "public, max-age=600")
			_, _ = w.Write([]byte(`body{background:url(https://shop.example.com/bg.png)}`))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<a href="https://shop.example.com/wp-admin/">admin</a> mail shop@shop.example.com`))
		}
	}))
	defer backend.Close()

	firstRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(firstRoot, "index.html"), []byte("FIRST SITE"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Global: config.GlobalConfig{
			WorkerCount: "1", LogLevel: "error", LogFormat: "text",
			Cache: config.CacheConfig{Enabled: true, MemoryLimit: config.ByteSize(1 << 20)},
		},
		Domains: []config.Domain{
			{Host: "first.example.org", Root: firstRoot, Type: "static", SSL: config.SSLConfig{Mode: "off"}},
			{
				Host: "shop.example.com", Type: "proxy",
				SSL: config.SSLConfig{Mode: "auto", ForceSSL: true},
				Proxy: config.ProxyConfig{
					Upstreams:             []config.Upstream{{Address: backend.URL, Weight: 1}},
					AllowPrivateUpstreams: true,
				},
				Cache: config.DomainCache{Enabled: true, TTL: 600},
			},
		},
	}
	s := New(cfg, logger.New("error", "text"))
	t.Cleanup(func() { s.cancel() })

	// One live link, one expired, one for a domain that no longer exists.
	now := time.Now().UTC()
	stored := []preview.Entry{
		{Token: "live", Domain: "shop.example.com", Host: "p-live.203-0-113-7.sslip.io", Port: "80", Created: now, Expires: now.Add(time.Hour)},
		{Token: "old", Domain: "shop.example.com", Host: "p-old.203-0-113-7.sslip.io", Port: "80", Created: now.Add(-2 * time.Hour), Expires: now.Add(-time.Hour)},
		{Token: "gone", Domain: "deleted.example.net", Host: "p-gone.203-0-113-7.sslip.io", Port: "80", Created: now, Expires: now.Add(time.Hour)},
	}
	data, _ := json.Marshal(stored)
	path := filepath.Join(t.TempDir(), "previews.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.previews.SetPath(path); err != nil {
		t.Fatal(err)
	}
	const ph = "p-live.203-0-113-7.sslip.io"

	do := func(method, host, target, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, target, rd)
		req.Host = host
		req.Header.Set("Accept-Encoding", "gzip, br")
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		if body != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		s.handleHTTP(rec, req)
		return rec
	}

	// Page: served (no HTTPS redirect for the preview), URLs rewritten, the
	// e-mail address left alone, noindex added.
	rec := do(http.MethodGet, ph, "/", "")
	if rec.Code != 200 || rec.Body.String() != `<a href="http://`+ph+`/wp-admin/">admin</a> mail shop@shop.example.com` {
		t.Fatalf("page: %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Robots-Tag") == "" || rec.Header().Get("Strict-Transport-Security") != "" {
		t.Errorf("headers: %v", rec.Header())
	}
	mu.Lock()
	// The client's Accept-Encoding is dropped; Go's transport may add its own
	// gzip, which it also decodes before the body reaches the rewriter.
	if seen["xfh"] != "shop.example.com" || seen["xfp"] != "https" || strings.Contains(seen["ae"], "br") {
		t.Errorf("backend saw X-Forwarded-Host=%q X-Forwarded-Proto=%q Accept-Encoding=%q; want shop.example.com, https, not the client's", seen["xfh"], seen["xfp"], seen["ae"])
	}
	mu.Unlock()

	// Redirect and cookie.
	rec = do(http.MethodGet, ph, "/login", "")
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusFound || loc != "http://"+ph+"/wp-admin/" {
		t.Errorf("login: %d Location %q", rec.Code, loc)
	}
	if c := rec.Header().Get("Set-Cookie"); strings.Contains(strings.ToLower(c), "domain=") || strings.Contains(strings.ToLower(c), "secure") || !strings.HasPrefix(c, "sess=1") {
		t.Errorf("Set-Cookie %q", c)
	}

	// A form posted through the preview reaches the site with the real origin.
	do(http.MethodPost, ph, "/save", "home=http%3A%2F%2F"+ph+"%2F")
	mu.Lock()
	if seen["body"] != "home=https%3A%2F%2Fshop.example.com%2F" {
		t.Errorf("backend got body %q", seen["body"])
	}
	mu.Unlock()

	// The preview neither reads nor fills the real site's cache.
	for i := 0; i < 2; i++ {
		rec = do(http.MethodGet, ph, "/a.css", "")
		if rec.Header().Get("X-Cache") == "HIT" || !strings.Contains(rec.Body.String(), "http://"+ph+"/bg.png") {
			t.Fatalf("preview css %d: X-Cache=%q body %q", i, rec.Header().Get("X-Cache"), rec.Body.String())
		}
	}
	real := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/a.css", nil)
	req.Host = "shop.example.com"
	s.handleRequest(real, req)
	if real.Header().Get("X-Cache") == "HIT" || !strings.Contains(real.Body.String(), "https://shop.example.com/bg.png") {
		t.Errorf("real site after preview: X-Cache=%q body %q", real.Header().Get("X-Cache"), real.Body.String())
	}
	// Control: the real site's cache does work, so the checks above can fail.
	real = httptest.NewRecorder()
	s.handleRequest(real, req)
	if real.Header().Get("X-Cache") != "HIT" {
		t.Errorf("control: second real request X-Cache=%q, want HIT", real.Header().Get("X-Cache"))
	}

	// Control: the real host on plain HTTP still redirects to HTTPS.
	if rec = do(http.MethodGet, "shop.example.com", "/", ""); rec.Code != http.StatusMovedPermanently {
		t.Errorf("real host on HTTP: %d", rec.Code)
	}

	// Expired link, and a link whose domain is gone: 410, never the
	// router's fallback site.
	for _, h := range []string{"p-old.203-0-113-7.sslip.io", "p-gone.203-0-113-7.sslip.io"} {
		rec = do(http.MethodGet, h, "/", "")
		if rec.Code != http.StatusGone || strings.Contains(rec.Body.String(), "FIRST SITE") {
			t.Errorf("%s: %d %q", h, rec.Code, rec.Body.String())
		}
	}
	// Behind a port mapping the browser's port is kept in rewritten URLs.
	if rec = do(http.MethodGet, ph+":18080", "/login", ""); rec.Header().Get("Location") != "http://"+ph+":18080/wp-admin/" {
		t.Errorf("mapped port: Location %q", rec.Header().Get("Location"))
	}

	// A made-up preview name is an unknown host like any other.
	if rec = do(http.MethodGet, "p-nope.203-0-113-7.sslip.io", "/", ""); rec.Code != http.StatusMisdirectedRequest {
		t.Errorf("unknown preview name: %d", rec.Code)
	}
}

// A domain that requires a client certificate is never served through a
// preview link: the request arrives without TLS and clientCertRefusal
// answers 403 for "require" (the admin API also refuses to create one).
func TestWebsitePreviewKeepsClientCertRequirement(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Global: config.GlobalConfig{WorkerCount: "1", LogLevel: "error", LogFormat: "text"},
		Domains: []config.Domain{{Host: "mtls.example.com", Root: root, Type: "static",
			SSL: config.SSLConfig{Mode: "off", ClientCA: "/nonexistent/ca.pem", ClientAuth: "require"}}},
	}
	s := New(cfg, logger.New("error", "text"))
	t.Cleanup(func() { s.cancel() })
	e, err := s.previews.Create("mtls.example.com", "203-0-113-7.sslip.io", "80", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = e.Host
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
	s.handleHTTP(rec, req)
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "SECRET") {
		t.Errorf("mTLS domain through preview: %d %q", rec.Code, rec.Body.String())
	}
}
