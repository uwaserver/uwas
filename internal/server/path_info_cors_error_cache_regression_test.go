package server

import (
	"net"
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
)

// F73059: REQUEST_FILENAME is the script of a PATH_INFO request, so front
// controller rules leave /plugin.php/x to /plugin.php.
func TestFrontControllerRulesLeavePathInfoScripts(t *testing.T) {
	files := map[string]string{
		".htaccess": "RewriteEngine On\nRewriteRule ^blocked\\.php$ - [F]\n" + wordPressRules("/"),
		"index.php": "x", "plugin.php": "x", "blocked.php": "x", "photo.jpg": "x", "sub/tool.php": "x",
	}
	want := map[string]string{
		"/my-page":           "ran /index.php",
		"/plugin.php":        "ran /plugin.php",
		"/missing.php/x":     "ran /index.php",
		"/photo.jpg/x":       "ran /index.php",
		"/plugin.php/x":      "ran /plugin.php",
		"/plugin.php/x/y?q":  "ran /plugin.php",
		"/sub/tool.php/a":    "ran /sub/tool.php",
		"/index.php/archive": "ran /index.php",
	}
	get := htaccessPHPSite(t, files, nil)
	for target, body := range want {
		if got := get(target).Body.String(); got != body {
			t.Errorf(".htaccess %s: %q, want %q", target, got, body)
		}
	}
	// A rule refusing the script itself refuses it with a path behind it too.
	for _, target := range []string{"/blocked.php", "/blocked.php/x"} {
		if code := get(target).Code; code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", target, code)
		}
	}

	files[".htaccess"] = "RewriteEngine On\nRewriteRule ^blocked\\.php$ - [F]\n"
	get = htaccessPHPSite(t, files, nil)
	for target, code := range map[string]int{"/blocked.php/x": 403, "/plugin.php/x": 200} {
		if got := get(target).Code; got != code {
			t.Errorf("without front controller %s: %d, want %d", target, got, code)
		}
	}

	delete(files, ".htaccess")
	get = htaccessPHPSite(t, files, func(d *config.Domain) {
		d.Rewrites = []config.RewriteRule{{Match: "^/(.*)$", To: "/index.php", Conditions: []string{"!is_file", "!is_dir"}}}
	})
	for target, body := range want {
		if got := get(target).Body.String(); got != body {
			t.Errorf("rewrites %s: %q, want %q", target, got, body)
		}
	}
}

// Now that such a request runs the script, whatever closes the script closes it
// with a path behind it as well.
func TestPathInfoScriptKeepsItsDenials(t *testing.T) {
	wp := wordPressRules("/")
	for name, files := range map[string]map[string]string{
		"Files":           {".htaccess": wp + "<Files \"plugin.php\">\nRequire all denied\n</Files>\n"},
		"Files old style": {".htaccess": wp + "<Files plugin.php>\nOrder allow,deny\nDeny from all\n</Files>\n"},
		"FilesMatch":      {".htaccess": wp + "<FilesMatch \"^plugin\\.php$\">\nRequire all denied\n</FilesMatch>\n"},
		"sub Files":       {".htaccess": wp, "sub/.htaccess": "<FilesMatch \"\\.php$\">\nRequire all denied\n</FilesMatch>\n"},
		"sub Require":     {".htaccess": wp, "sub/.htaccess": "Require all denied\n"},
		"sub rewrite":     {".htaccess": wp, "sub/.htaccess": "RewriteEngine On\nRewriteRule \\.php$ - [F]\n"},
		"sub exact":       {".htaccess": wp, "sub/.htaccess": "RewriteEngine On\nRewriteRule ^plugin\\.php$ - [F]\n"},
		"RedirectMatch":   {".htaccess": wp + "RedirectMatch 403 ^/(sub/)?plugin\\.php$\n"},
	} {
		files["index.php"], files["plugin.php"], files["sub/plugin.php"] = "x", "x", "x"
		script := "/plugin.php"
		if len(name) > 4 && name[:4] == "sub " {
			script = "/sub/plugin.php"
		}
		get := htaccessPHPSite(t, files, nil)
		if code := get(script).Code; code != http.StatusForbidden {
			t.Errorf("%s: %s: %d, want 403", name, script, code)
		}
		for _, tail := range []string{"/x", "/", "/x.php", "//x"} {
			if rec := get(script + tail); rec.Body.String() == "ran "+script {
				t.Errorf("%s: %s%s ran the refused script", name, script, tail)
			}
		}
	}
}

// F73063: a lifetime a Header directive gives a page is not kept on an error.
func TestHtaccessCacheLifetimeNotOnErrors(t *testing.T) {
	get := htaccessPHPSite(t, map[string]string{"app.css": "x", "private/a.css": "x",
		"private/.htaccess": "Require all denied\n",
		".htaccess": "<FilesMatch \"\\.css$\">\nHeader set Cache-Control \"public, max-age=31536000\"\nHeader set Expires \"Thu, 31 Dec 2037 23:55:55 GMT\"\n</FilesMatch>\n" +
			"<FilesMatch \"\\.js$\">\nHeader set Cache-Control \"no-store\"\n</FilesMatch>\nHeader set X-Mine 1\n"},
		func(d *config.Domain) { d.Type = "static" })
	for _, tc := range []struct {
		target, cc string
		code       int
		expires    bool
	}{
		{"/app.css", "public, max-age=31536000", 200, true},
		{"/missing.js", "no-store", 404, false},
		{"/missing.css", "", 404, false},
		{"/private/a.css", "", 403, false},
	} {
		rec := get(tc.target)
		h := rec.Header()
		if rec.Code != tc.code || h.Get("Cache-Control") != tc.cc || (h.Get("Expires") != "") != tc.expires || h.Get("X-Mine") != "1" {
			t.Errorf("%s: %d Cache-Control %q Expires %q X-Mine %q", tc.target, rec.Code, h.Get("Cache-Control"), h.Get("Expires"), h.Get("X-Mine"))
		}
	}
}

// F73064: a browser refuses a response with two Access-Control-Allow-Origin
// values, which cors on a site whose PHP sends its own produced.
func TestCORSHeadersNotDoubledByPHP(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "index.php"), []byte("x"), 0o644)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Expose-Headers", "X-WP-Total")
		w.Header().Add("Set-Cookie", "a=1")
		w.Header().Add("Set-Cookie", "b=2")
		w.Write([]byte("ok"))
	}))
	s := newDispatchTestServer(t, []config.Domain{{Host: "p.test", Type: "php", Root: root, SSL: config.SSLConfig{Mode: "off"},
		PHP:  config.PHPConfig{FPMAddress: ln.Addr().String()},
		CORS: config.CORSConfig{Enabled: true, AllowedOrigins: []string{"https://app.test"}, AllowCredentials: true}}})
	for _, origin := range []string{"https://other.test", "https://app.test"} {
		req := httptest.NewRequest("GET", "/index.php", nil)
		req.Host = "p.test"
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		s.handleRequest(rec, req)
		for name, want := range map[string][]string{
			"Access-Control-Allow-Origin": {origin}, "Access-Control-Allow-Credentials": {"true"},
			"Access-Control-Expose-Headers": {"X-WP-Total"}, "Set-Cookie": {"a=1", "b=2"},
		} {
			if got := rec.Header().Values(name); !slices.Equal(got, want) {
				t.Errorf("%s: %s = %q, want %q", origin, name, got, want)
			}
		}
	}
}

// F73065: the background refresh of a stale page asks for the file the
// .htaccess DirectoryIndex names, as the request did.
func TestStaleRefreshKeepsDirectoryIndex(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{".htaccess": "DirectoryIndex home.html\nHeader set X-Mine 1\n", "home.html": "home", "index.html": "wrong"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := newDispatchTestServer(t, []config.Domain{{Host: "p.test", Type: "static", Root: root, SSL: config.SSLConfig{Mode: "off"},
		Htaccess: config.HtaccessConfig{Mode: "import"}, Cache: config.DomainCache{Enabled: true, TTL: 60}}})
	s.cache = cache.NewEngine(s.ctx, 1<<20, "", 0, s.logger)
	s.config.Global.Cache.StaleWhileRevalidate = true
	s.config.Global.Cache.GraceTTL = 3600
	get := func() (string, string) {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = "p.test"
		rec := httptest.NewRecorder()
		s.handleRequest(rec, req)
		if rec.Header().Get("X-Mine") != "1" {
			t.Errorf("%s answer without the Header rule", rec.Header().Get("X-Cache"))
		}
		return rec.Header().Get("X-Cache"), rec.Body.String()
	}
	if _, body := get(); body != "home" {
		t.Fatalf("first answer %q", body)
	}
	if status, body := get(); status != cache.StatusHit || body != "home" {
		t.Fatalf("cached answer %q %q", status, body)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "p.test"
	key := s.cache.Key(req)
	entry, _ := s.cache.GetByKey(key)
	stale := *entry
	stale.Created = time.Now().Add(-2 * time.Minute)
	s.cache.SetByKey(key, &stale)
	if status, body := get(); status != cache.StatusStale || body != "home" {
		t.Fatalf("stale answer %q %q", status, body)
	}
	for deadline := time.Now().Add(10 * time.Second); s.revalActive.Load() != 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if status, body := get(); status != cache.StatusHit || body != "home" {
		t.Errorf("after the refresh: %q %q, want the DirectoryIndex page", status, body)
	}
}

// F73066: a location root on a PHP site does not hand out script source.
func TestLocationRootRefusesPHPSource(t *testing.T) {
	get := htaccessPHPSite(t, map[string]string{"index.php": "x", "assets/a.css": "css",
		"assets/config.php": "<?php $pass='s3cret';", "assets/Config.PHP": "<?php $pass='s3cret';", "assets/old.php.bak": "<?php"},
		func(d *config.Domain) {
			d.Locations = []config.LocationConfig{{Match: "/assets/", Root: filepath.Join(d.Root, "assets")}}
		})
	for target, code := range map[string]int{"/assets/a.css": 200, "/assets/old.php.bak": 403, "/assets/none.css": 404,
		"/assets/config.php": 403, "/assets/Config.PHP": 403} {
		if rec := get(target); rec.Code != code {
			t.Errorf("%s: %d %q, want %d", target, rec.Code, rec.Body.String(), code)
		}
	}
}
