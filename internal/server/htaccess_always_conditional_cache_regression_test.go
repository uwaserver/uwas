package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
)

// F73109: "Header always set" covers error responses in Apache; the lifetime
// withdrawn from errors (F73063) is that of the plain and "onsuccess" forms.
func TestHeaderAlwaysLifetimeKeptOnErrors(t *testing.T) {
	get := htaccessPHPSite(t, map[string]string{
		".htaccess": "<FilesMatch \"^plain\">\nHeader set Cache-Control \"max-age=60\"\nHeader onsuccess set Expires \"Thu, 31 Dec 2037 23:55:55 GMT\"\n</FilesMatch>\n" +
			"<FilesMatch \"^always\">\nHeader always set Cache-Control \"max-age=60\"\nHeader always set Expires \"Thu, 31 Dec 2037 23:55:55 GMT\"\n</FilesMatch>\n" +
			"<FilesMatch \"^both\">\nHeader set Cache-Control \"max-age=60\"\nHeader always set Cache-Control \"max-age=60\"\n</FilesMatch>\n" +
			"<FilesMatch \"^differ\">\nHeader always set Cache-Control \"max-age=60\"\nHeader set Cache-Control \"max-age=900\"\n</FilesMatch>\n"},
		func(d *config.Domain) { d.Type = "static" })
	if h := get("/plain.css").Header(); h.Get("Cache-Control") != "" || h.Get("Expires") != "" {
		t.Fatalf("control: plain rule kept on a 404: %v", h)
	}
	t.Log("CONTROL OK")
	for _, target := range []string{"/always.css", "/both.css", "/differ.css"} {
		rec := get(target)
		cc, exp := rec.Header().Get("Cache-Control"), rec.Header().Get("Expires")
		t.Logf("%s %d EXPECTED: max-age=60 ACTUAL: %q (Expires %q)", target, rec.Code, cc, exp)
		if rec.Code != 404 || cc != "max-age=60" || target == "/always.css" && exp == "" {
			t.Errorf("PROBLEM CONFIRMED: %s lost its \"always\" header", target)
		}
	}
}

// cachedStaticSite serves files from a cached static domain with .htaccess on.
func cachedStaticSite(t *testing.T, cached bool, files map[string]string) (*Server, func(string, ...string) *httptest.ResponseRecorder) {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := newDispatchTestServer(t, []config.Domain{{Host: "p.test", Type: "static", Root: root, SSL: config.SSLConfig{Mode: "off"},
		Htaccess: config.HtaccessConfig{Mode: "import"}, Cache: config.DomainCache{Enabled: cached, TTL: 2}}})
	s.cache = cache.NewEngine(s.ctx, 1<<20, "", 0, s.logger)
	s.config.Global.Cache.StaleWhileRevalidate = true
	s.config.Global.Cache.GraceTTL = 3600
	return s, func(target string, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", target, nil)
		req.Host = "p.test"
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		rec := httptest.NewRecorder()
		s.handleRequest(rec, req)
		return rec
	}
}

// F73110: what a conditional Header rule did for the visitor who filled the
// cache is not replayed to one its condition does not hold for, and vice versa.
func TestConditionalHeaderNotCachedForOthers(t *testing.T) {
	files := map[string]string{"a.txt": "a", "b.txt": "b",
		".htaccess": "SetEnvIf Origin \"^https://app\\.test$\" CORS=1\n" +
			"Header set Access-Control-Allow-Origin \"https://app.test\" env=CORS\n" +
			"Header append X-Tag visitor env=CORS\nHeader append X-Tag everyone\n" +
			"Header unset Last-Modified env=CORS\nHeader set Accept-Ranges none env=CORS\nHeader set X-Mine 1\n"}
	origin := []string{"Origin", "https://app.test"}
	ask := func(get func(string, ...string) *httptest.ResponseRecorder, target string, app bool) (string, string) {
		want := "acao= tag=everyone modified=true ranges=bytes mine=1"
		var h []string
		if app {
			want, h = "acao=https://app.test tag=visitor,everyone modified=false ranges=none mine=1", origin
		}
		r := get(target, h...).Header()
		got := fmt.Sprintf("acao=%s tag=%s modified=%v ranges=%s mine=%s", strings.Join(r.Values("Access-Control-Allow-Origin"), ","),
			strings.Join(r.Values("X-Tag"), ","), r.Get("Last-Modified") != "", strings.Join(r.Values("Accept-Ranges"), ","), r.Get("X-Mine"))
		if got == want {
			return r.Get("X-Cache"), ""
		}
		return r.Get("X-Cache"), "EXPECTED: " + want + " ACTUAL: " + got
	}
	_, plain := cachedStaticSite(t, false, files)
	for _, app := range []bool{true, false} {
		if _, msg := ask(plain, "/a.txt", app); msg != "" {
			t.Fatal("control:", msg)
		}
	}
	s, get := cachedStaticSite(t, true, files)
	t.Log("CONTROL OK")
	round := func(name string) {
		for _, first := range []struct {
			target string
			app    bool
		}{{"/a.txt", true}, {"/b.txt", false}} {
			for _, app := range []bool{first.app, !first.app, first.app, !first.app} {
				if status, msg := ask(get, first.target, app); msg != "" {
					t.Errorf("PROBLEM CONFIRMED: %s %s app=%v %s: %s", name, first.target, app, status, msg)
				}
			}
		}
	}
	round("fresh")
	for _, app := range []bool{true, false} {
		if status, _ := ask(get, "/a.txt", app); status != cache.StatusHit && status != cache.StatusStale {
			t.Errorf("app=%v: %q, want a cached answer", app, status)
		}
	}
	time.Sleep(2100 * time.Millisecond) // the entries' TTL
	if status, _ := ask(get, "/a.txt", true); status != cache.StatusStale {
		t.Errorf("%q, want a stale answer", status)
	}
	round("stale")
	waitRefresh(t, s)
	round("refreshed")
}

func makeStale(t *testing.T, s *Server, target string) {
	t.Helper()
	req := httptest.NewRequest("GET", target, nil)
	req.Host = "p.test"
	key := s.cache.Key(req)
	entry, _ := s.cache.GetByKey(key)
	if entry == nil {
		t.Fatal("not cached")
	}
	stale := *entry
	stale.Created = time.Now().Add(-2 * time.Minute)
	s.cache.SetByKey(key, &stale)
}

func waitRefresh(t *testing.T, s *Server) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); s.revalActive.Load() != 0; {
		if time.Now().After(deadline) {
			t.Fatal("refresh did not end")
		}
		time.Sleep(time.Millisecond)
	}
}

// F73111: a refresh answered with a Vary the key cannot express drops the
// stale entry, as runRevalidate says, instead of serving it until grace ends.
func TestRefreshWithUncoveredVaryDropsStaleEntry(t *testing.T) {
	for _, tc := range []struct{ name, vary, want string }{
		{"covered", "Accept-Encoding", "new"}, {"cookie", "Cookie", "new"}, {"uncovered", "Accept-Language", "new"},
	} {
		var hits atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				w.Write([]byte("old"))
				return
			}
			w.Header().Set("Vary", tc.vary)
			w.Write([]byte("new"))
		}))
		defer up.Close()
		s := newDispatchTestServer(t, []config.Domain{{Host: "p.test", Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
			Proxy: config.ProxyConfig{Upstreams: []config.Upstream{{Address: up.URL}}}, Cache: config.DomainCache{Enabled: true, TTL: 60}}})
		s.cache = cache.NewEngine(s.ctx, 1<<20, "", 0, s.logger)
		s.config.Global.Cache.StaleWhileRevalidate = true
		s.config.Global.Cache.GraceTTL = 3600
		get := func() string {
			req := httptest.NewRequest("GET", "/x", nil)
			req.Host = "p.test"
			rec := httptest.NewRecorder()
			s.handleRequest(rec, req)
			return rec.Body.String()
		}
		if a, b := get(), get(); a != "old" || b != "old" {
			t.Fatalf("%s: control: %q %q", tc.name, a, b)
		}
		makeStale(t, s, "/x")
		if got := get(); got != "old" {
			t.Fatalf("%s: stale answer %q", tc.name, got)
		}
		waitRefresh(t, s)
		got := get()
		if tc.name != "uncovered" {
			if got != tc.want {
				t.Fatalf("%s: control: %q", tc.name, got)
			}
			t.Log("CONTROL OK")
			continue
		}
		t.Logf("EXPECTED: %q ACTUAL: %q", tc.want, got)
		if got != tc.want {
			t.Error("PROBLEM CONFIRMED: the stale copy is still served after the refresh")
		}
	}
}
