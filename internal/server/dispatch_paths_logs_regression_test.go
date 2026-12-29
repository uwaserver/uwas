package server

import (
	"net"
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/handler/static"
	"github.com/uwaserver/uwas/internal/middleware"
)

func dispatchPathGet(s *Server, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", target, nil)
	req.Host = "h.test"
	rec := httptest.NewRecorder()
	s.handleRequest(rec, req)
	return rec
}

// F73650: a rewrite changed the URL the access log, the request statistics and
// the panel's log read afterwards: every page of a site with pretty URLs was
// recorded as the page behind it.
func TestRewriteLeavesLoggedURLAlone(t *testing.T) {
	s := newDispatchTestServer(t, []config.Domain{{Host: "h.test", Type: "static",
		Root: htaccessTree(t, map[string]string{
			".htaccess":  "RewriteEngine On\nRewriteRule ^blog/(.*)$ /page.html?p=$1 [L]\n",
			"page.html":  "PAGE",
			"plain.html": "PLAIN",
		}),
		SSL: config.SSLConfig{Mode: "off"}, Htaccess: config.HtaccessConfig{Mode: "import"}}})
	for _, target := range []string{"/plain.html?a=1", "/blog/first-post?ref=mail"} {
		req := httptest.NewRequest("GET", target, nil)
		req.Host = "h.test"
		rec := httptest.NewRecorder()
		s.handleRequest(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s: status %d", target, rec.Code)
		}
		if got := middleware.SanitizeURI(req); got != target {
			t.Errorf("access log would record %q for %q", got, target)
		}
		if s.analytics != nil {
			path, _, _ := strings.Cut(target, "?")
			if snap := s.analytics.GetHost("h.test"); snap == nil || snap.TopPaths[path] != 1 {
				t.Errorf("analytics has %v, want %s", snap, path)
			}
		}
	}
}

// F73651: internal rewrites of ".php" and "/wp-admin" URLs were skipped even
// when nothing exists there. WordPress' own rules for a subdirectory network
// map /site1/wp-login.php and /site1/wp-admin/... to the real files.
func TestHtaccessRewritesMissingScripts(t *testing.T) {
	root := htaccessTree(t, map[string]string{
		".htaccess": `RewriteEngine On
RewriteBase /
RewriteRule ^index\.php$ - [L]
RewriteRule ^([_0-9a-zA-Z-]+/)?wp-admin$ $1wp-admin/ [R=301,L]
RewriteCond %{REQUEST_FILENAME} -f [OR]
RewriteCond %{REQUEST_FILENAME} -d
RewriteRule ^ - [L]
RewriteRule ^([_0-9a-zA-Z-]+/)?(wp-(content|admin|includes).*) $2 [L]
RewriteRule ^([_0-9a-zA-Z-]+/)?(.*\.php)$ $2 [L]
RewriteRule . index.php [L]
`,
		"index.php": "<?php", "wp-login.php": "<?php", "wp-admin/admin.php": "<?php",
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(fcgi.ProcessEnv(r)["SCRIPT_FILENAME"]))
	}))
	s := newDispatchTestServer(t, []config.Domain{{Host: "h.test", Type: "php", Root: root,
		SSL: config.SSLConfig{Mode: "off"}, Htaccess: config.HtaccessConfig{Mode: "import"},
		PHP: config.PHPConfig{FPMAddress: ln.Addr().String()}}})
	for target, script := range map[string]string{
		"/wp-login.php":             "wp-login.php",
		"/wp-admin/admin.php":       "wp-admin/admin.php",
		"/hello-world/":             "index.php",
		"/site1/wp-login.php":       "wp-login.php",
		"/site1/wp-admin/admin.php": "wp-admin/admin.php",
	} {
		rec := dispatchPathGet(s, target)
		if got, want := rec.Body.String(), filepath.Join(root, script); rec.Code != 200 || got != want {
			t.Errorf("%s ran %q (status %d), want %s", target, got, rec.Code, want)
		}
	}
}

func locationRootServer(t *testing.T, d config.Domain, files map[string]string) *Server {
	t.Helper()
	d.Host, d.Type, d.SSL = "h.test", "static", config.SSLConfig{Mode: "off"}
	d.Root = htaccessTree(t, map[string]string{"index.html": "home", "app.css": "x"})
	d.Locations = []config.LocationConfig{{Match: "/docs/", Root: htaccessTree(t, files)}}
	return newDispatchTestServer(t, []config.Domain{d})
}

// F73652: files of a location with its own root got no Cache-Control from
// browser_cache, although the panel's preview says they do.
func TestLocationRootGetsBrowserCache(t *testing.T) {
	d := config.Domain{BrowserCache: config.BrowserCache{HTML: "no-cache", Assets: "public, max-age=3600",
		Immutable: "immutable", ImmutablePaths: []string{"/docs/build/*"}}}
	s := locationRootServer(t, d, map[string]string{"a.html": "A", "a.css": "x", "build/a.js": "x", "sub/index.html": "I"})
	d.Locations = []config.LocationConfig{{Match: "/docs/", Root: "/x"}}
	for _, p := range []string{"/app.css", "/docs/a.html", "/docs/a.css", "/docs/build/a.js", "/docs/sub/"} {
		rec := dispatchPathGet(s, p)
		want := static.ResolveCacheControl(&d, p, false).Value
		if got := rec.Header().Get("Cache-Control"); rec.Code != 200 || got != want {
			t.Errorf("%s: %d, Cache-Control %q, the panel says %q", p, rec.Code, got, want)
		}
	}
	if rec := dispatchPathGet(s, "http://h.test//docs/a.css"); rec.Code != 200 {
		t.Errorf("repeated slash: %d", rec.Code)
	}
	// An error keeps no lifetime.
	if rec := dispatchPathGet(s, "/docs/missing.css"); rec.Code != 404 || rec.Header().Get("Cache-Control") != "" {
		t.Errorf("missing file: %d, Cache-Control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

// F73653: the type of a file below a location's root was guessed from its
// content, so an unknown file with markup in it ran as a page; the domain's own
// root sends such a file as a download.
func TestLocationRootTypesLikeDomainRoot(t *testing.T) {
	s := locationRootServer(t, config.Domain{}, map[string]string{
		"a.html": "<p>a", "upload.dat": "<html><script>alert(1)</script>", "notes": "<html>x"})
	for p, want := range map[string]string{
		"/docs/a.html": "text/html; charset=utf-8", "/docs/upload.dat": "application/octet-stream",
		"/docs/notes": "application/octet-stream",
	} {
		if got := dispatchPathGet(s, p).Header().Get("Content-Type"); got != want {
			t.Errorf("%s: Content-Type %q, want %q", p, got, want)
		}
	}
}

// F73654: the listing of a location's root named the hidden files and script
// copies the server refuses to hand out.
func TestLocationRootListingHidesRefusedFiles(t *testing.T) {
	s := locationRootServer(t, config.Domain{DirectoryListing: true}, map[string]string{
		"files/a.zip": "z", "files/.env": "S", "files/.git/config": "g", "files/db.php.bak": "b"})
	rec := dispatchPathGet(s, "/docs/files/")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "/docs/files/a.zip") {
		t.Fatalf("listing: %d %q", rec.Code, body)
	}
	for _, name := range []string{".env", ".git", "db.php.bak"} {
		if strings.Contains(body, name) {
			t.Errorf("listing names %s", name)
		}
	}
	if rec := dispatchPathGet(s, "/docs/files"); rec.Code != 301 || !strings.HasSuffix(rec.Header().Get("Location"), "files/") {
		t.Errorf("no slash: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

// F73655: strip_prefix compared the escaped path with the plain prefix, so a
// prefix with a space or a letter such as "ü" was matched but not stripped.
func TestLocationStripPrefixNonASCII(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(r.URL.EscapedPath()))
	}))
	defer up.Close()
	s := newDispatchTestServer(t, []config.Domain{{Host: "h.test", Type: "static", Root: t.TempDir(),
		SSL: config.SSLConfig{Mode: "off"}, Proxy: config.ProxyConfig{AllowPrivateUpstreams: true},
		Locations: []config.LocationConfig{
			{Match: "/api/", ProxyPass: up.URL, StripPrefix: true},
			{Match: "/ürünler/", ProxyPass: up.URL, StripPrefix: true},
			{Match: "/my files", ProxyPass: up.URL, StripPrefix: true},
		}}})
	for target, want := range map[string]string{
		"/api/a%2Fb":  "/a%2Fb",
		"/api/%C3%BC": "/%C3%BC",
		"/" + url.PathEscape("ürünler") + "/a%2Fb": "/a%2Fb",
		"/%c3%bcr%c3%bcnler/x":                     "/x",
		"/my%20files/x%20y":                        "/x%20y",
		"/my%20files":                              "/",
		"//api/x":                                  "/x",
	} {
		if got := dispatchPathGet(s, "http://h.test"+target).Body.String(); got != want {
			t.Errorf("%s reached the upstream as %q, want %q", target, got, want)
		}
	}
}

// F73656: a Cache-Control given under a location's headers stayed on errors,
// so browsers and CDNs kept a 404 as long as the file; cache_control is
// withdrawn from them.
func TestLocationHeadersLifetimeNotOnErrors(t *testing.T) {
	const life = "public, max-age=31536000"
	s := newDispatchTestServer(t, []config.Domain{{Host: "h.test", Type: "static",
		Root: htaccessTree(t, map[string]string{"a/x.css": "x", "b/x.css": "x", "c/x.css": "x"}),
		SSL:  config.SSLConfig{Mode: "off"},
		Locations: []config.LocationConfig{
			{Match: "/a/", CacheControl: life},
			{Match: "/b/", Headers: map[string]string{"cache-control": life}},
			{Match: "/c/", Headers: map[string]string{"Cache-Control": "no-store"}},
		}}})
	for p, want := range map[string]string{
		"/a/x.css": life, "/a/gone.css": "", "/b/x.css": life, "/b/gone.css": "",
		"/c/x.css": "no-store", "/c/gone.css": "no-store",
	} {
		if got := dispatchPathGet(s, p).Header().Get("Cache-Control"); got != want {
			t.Errorf("%s: Cache-Control %q, want %q", p, got, want)
		}
	}
}

// F73657: the redirect from the bare name to the "www" one carried no
// Strict-Transport-Security, which the HSTS preload list requires of it.
func TestCanonicalRedirectCarriesHSTS(t *testing.T) {
	const hsts = "max-age=31536000; includeSubDomains; preload"
	s := newDispatchTestServer(t, []config.Domain{{Host: "h.test", Type: "static", Root: htaccessTree(t, map[string]string{"index.html": "x"}),
		SSL: config.SSLConfig{Mode: "off"}, CanonicalHost: "www", Aliases: []string{"www.h.test"},
		SecurityHeaders: config.SecurityHeadersConfig{StrictTransportSecurity: hsts}}})
	for _, host := range []string{"www.h.test", "h.test"} {
		req := httptest.NewRequest("GET", "https://"+host+"/", nil)
		rec := httptest.NewRecorder()
		s.handleRequest(rec, req)
		if want := map[string]int{"www.h.test": 200, "h.test": 301}[host]; rec.Code != want {
			t.Fatalf("%s: status %d, want %d", host, rec.Code, want)
		}
		if got := rec.Header().Get("Strict-Transport-Security"); got != hsts {
			t.Errorf("%s (%d): Strict-Transport-Security %q", host, rec.Code, got)
		}
	}
}
