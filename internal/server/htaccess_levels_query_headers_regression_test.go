package server

import (
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"net"

	"github.com/uwaserver/uwas/internal/config"
)

// htaccessPHPSite serves files as a PHP site whose scripts answer with the
// SCRIPT_NAME they were started as and send two headers of their own.
func htaccessPHPSite(t *testing.T, files map[string]string, mod func(*config.Domain)) func(string) *httptest.ResponseRecorder {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Generator", "PHP-App")
		w.Header().Set("X-Frame-Options", "ALLOWALL")
		w.Header().Set("Cache-Control", "private")
		w.Write([]byte("ran " + fcgi.ProcessEnv(r)["SCRIPT_FILENAME"][len(root):]))
	}))
	d := config.Domain{Host: "p.test", Type: "php", Root: root, SSL: config.SSLConfig{Mode: "off"},
		PHP: config.PHPConfig{FPMAddress: ln.Addr().String()}, Htaccess: config.HtaccessConfig{Mode: "import"}}
	if mod != nil {
		mod(&d)
	}
	s := newDispatchTestServer(t, []config.Domain{d})
	return func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", target, nil)
		req.Host = "p.test"
		req.Header.Set("User-Agent", "uwas-test")
		s.handleRequest(rec, req)
		return rec
	}
}

func wordPressRules(base string) string {
	return "RewriteEngine On\nRewriteBase " + base + "\nRewriteRule ^index\\.php$ - [L]\n" +
		"RewriteCond %{REQUEST_FILENAME} !-f\nRewriteCond %{REQUEST_FILENAME} !-d\nRewriteRule . " + base + "index.php [L]\n"
}

// F73034: a directory with its own RewriteEngine replaces the internal rewrites
// of the directories above it; their refusals and redirects still hold.
func TestSubdirRewriteEngineReplacesParentRewrites(t *testing.T) {
	guard := "RewriteEngine On\nRewriteRule secret - [F]\nRewriteRule ^blog/moved$ /elsewhere [R=301,L]\n"
	get := htaccessPHPSite(t, map[string]string{
		".htaccess": guard + wordPressRules("/"), "index.php": "x",
		"blog/.htaccess": wordPressRules("/blog/"), "blog/index.php": "x",
		"plain/keep.txt":    "x",
		"inherit/.htaccess": "RewriteEngine On\nRewriteOptions Inherit\n", "inherit/keep.txt": "x",
	}, nil)
	for target, want := range map[string]string{
		"/my-page":         "ran /index.php",
		"/plain/my-page":   "ran /index.php",
		"/inherit/my-page": "ran /index.php",
		"/blog/my-post":    "ran /blog/index.php",
		"/blog/a/b":        "ran /blog/index.php",
	} {
		if got := get(target).Body.String(); got != want {
			t.Errorf("%s: %q, want %q", target, got, want)
		}
	}
	if code := get("/blog/secret").Code; code != http.StatusForbidden {
		t.Errorf("the parent's refusal: %d, want 403", code)
	}
	if rec := get("/blog/moved"); rec.Code != http.StatusMovedPermanently {
		t.Errorf("the parent's redirect: %d, want 301", rec.Code)
	}
}

// F73035: mod_alias carries the request's query over to a target without one.
func TestRedirectKeepsQueryString(t *testing.T) {
	get := htaccessPHPSite(t, map[string]string{"index.php": "x",
		".htaccess": "Redirect 301 /old /new\nRedirect 301 /own /new?x=1\nRedirect 301 /frag /new#top\nRedirectMatch 302 ^/m/(.*)$ /n/$1\n"}, nil)
	for target, want := range map[string]string{
		"/old/p":            "/new/p",
		"/old/p?id=7&utm=a": "/new/p?id=7&utm=a",
		"/own?id=7":         "/new?x=1",
		"/frag?id=7":        "/new?id=7#top",
		"/m/a?id=7":         "/n/a?id=7",
	} {
		if got := get(target).Header().Get("Location"); got != want {
			t.Errorf("%s: Location %q, want %q", target, got, want)
		}
	}
}

// F73036: Header set and unset act on what PHP sends too.
func TestHeaderRulesApplyToPHPHeaders(t *testing.T) {
	files := map[string]string{"index.php": "x", "a.txt": "x",
		".htaccess": "Header set X-Mine 1\nHeader unset X-Generator\nHeader set X-Frame-Options DENY\nHeader add X-List a\nHeader add X-List b\n"}
	get := htaccessPHPSite(t, files, nil)
	for _, target := range []string{"/a.txt", "/index.php"} {
		h := get(target).Header()
		for name, want := range map[string][]string{
			"X-Mine": {"1"}, "X-Generator": nil, "X-Frame-Options": {"DENY"}, "X-List": {"a", "b"},
		} {
			if got := h.Values(name); !slices.Equal(got, want) {
				t.Errorf("%s: %s = %q, want %q", target, name, got, want)
			}
		}
	}
	// A header the operator configures stays the operator's.
	get = htaccessPHPSite(t, files, func(d *config.Domain) {
		d.Headers.Add = map[string]string{"X-Generator": "operator"}
	})
	if got := get("/index.php").Header().Values("X-Generator"); !slices.Contains(got, "operator") {
		t.Errorf("operator header = %q", got)
	}
}
