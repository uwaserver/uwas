package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

func proxiedPathsGet(s *Server, host, path, ua string) (int, string) {
	req := httptest.NewRequest("GET", path, nil)
	req.Host, req.RemoteAddr = host, "203.0.113.9:1234"
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	rec := httptest.NewRecorder()
	s.buildMiddlewareChain().ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// F73779: the built-in list of file names never served (package.json,
// .gitignore, ...) also refused them where an application answers. In Gitea,
// which the software library installs, those are pages of a repository.
func TestBuiltInBlockedPathsLeaveBackendsAlone(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("app " + r.URL.Path))
	}))
	defer backend.Close()
	root := t.TempDir()
	for _, f := range []string{"index.html", "package.json", ".env", "files/package.json", "files/a.txt"} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("file"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := config.LocationConfig{Match: "/files/", Root: filepath.Join(root, "files")}
	off := config.SSLConfig{Mode: "off"}
	upstream := config.ProxyConfig{Upstreams: []config.Upstream{{Address: backend.URL}}, AllowPrivateUpstreams: true}
	s := newDispatchTestServer(t, []config.Domain{
		{Host: "static.test", Type: "static", Root: root, SSL: off, Locations: []config.LocationConfig{
			{Match: "/app/", ProxyPass: backend.URL}},
			Rewrites: []config.RewriteRule{{Match: "^/app/x/(.*)$", To: "/$1"}}},
		{Host: "git.test", Type: "proxy", SSL: off, Proxy: upstream, Locations: []config.LocationConfig{files},
			Rewrites: []config.RewriteRule{{Match: "^/dl/(.*)$", To: "/files/$1"}}},
	})
	// Who answers: the application (with the path it saw), a file, or nobody.
	for _, c := range []struct{ host, path, want string }{
		{"git.test", "/me/repo", "app /me/repo"}, {"static.test", "/index.html", "file"}, {"git.test", "/files/a.txt", "file"},
		{"static.test", "/package.json", ""}, {"static.test", "/.env", ""}, {"static.test", "/app/../.env", ""},
		{"git.test", "/files/package.json", ""}, {"git.test", "/x/../files/package.json", ""},
		{"unknown.test", "/package.json", ""},
		// Rewrites do not lead from an application to files.
		{"git.test", "/dl/package.json", "app /files/package.json"},
		{"static.test", "/app/x/.env", "app /app/x/.env"},
		{"git.test", "/me/repo/src/branch/main/package.json", "app /me/repo/src/branch/main/package.json"},
		{"git.test", "/me/repo/src/branch/main/.gitignore", "app /me/repo/src/branch/main/.gitignore"},
		{"git.test", "/me/repo/src/branch/main/vendor/autoload.php", "app /me/repo/src/branch/main/vendor/autoload.php"},
		{"git.test", "/me/repo/wp-config.php.bak", "app /me/repo/wp-config.php.bak"},
		{"static.test", "/app/package.json", "app /app/package.json"},
	} {
		code, body := proxiedPathsGet(s, c.host, c.path, "Mozilla/5.0")
		if c.want == "" && code != 403 || c.want != "" && (code != 200 || body != c.want) {
			t.Errorf("%s%s: %d %q, want %q", c.host, c.path, code, body, c.want)
		}
	}
}

// F73780: a request without a User-Agent was always refused, which stopped
// payment callbacks; it is now up to global.block_empty_user_agent, also after
// a reload. Scanners stay blocked either way.
func TestEmptyUserAgentIsRefusedOnlyWhenAsked(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newDispatchTestServer(t, []config.Domain{{Host: "shop.test", Type: "static", Root: root, SSL: config.SSLConfig{Mode: "off"}}})
	check := func(when string, empty int) {
		t.Helper()
		for ua, want := range map[string]int{"Mozilla/5.0": 200, "sqlmap/1.8": 403, "": empty} {
			if got, _ := proxiedPathsGet(s, "shop.test", "/index.html", ua); got != want {
				t.Errorf("%s, User-Agent %q: %d, want %d", when, ua, got, want)
			}
		}
	}
	check("default", 200)
	cfg := &config.Config{Global: s.config.Global, Domains: s.config.Domains}
	cfg.Global.BlockEmptyUserAgent = true
	first := s
	s = New(cfg, first.logger)
	t.Cleanup(s.cancel)
	check("started with it", 403)
	s = first
	for _, on := range []bool{true, false} {
		s.configPath = filepath.Join(t.TempDir(), "uwas.yaml")
		yaml := fmt.Sprintf("global:\n  worker_count: \"1\"\n  block_empty_user_agent: %v\ndomains:\n  - host: shop.test\n    type: static\n    root: %s\n    ssl:\n      mode: \"off\"\n", on, root)
		if err := os.WriteFile(s.configPath, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := s.reload(); err != nil {
			t.Fatal(err)
		}
		if on {
			check("switched on", 403)
		} else {
			check("switched off", 200)
		}
	}
}
