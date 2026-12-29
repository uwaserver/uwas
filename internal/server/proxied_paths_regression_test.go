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

func proxiedPathsGet(s *Server, host, path, ua string) int {
	req := httptest.NewRequest("GET", path, nil)
	req.Host, req.RemoteAddr = host, "203.0.113.9:1234"
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	rec := httptest.NewRecorder()
	s.buildMiddlewareChain().ServeHTTP(rec, req)
	return rec.Code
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
			{Match: "/app/", ProxyPass: backend.URL}}},
		{Host: "git.test", Type: "proxy", SSL: off, Proxy: upstream, Locations: []config.LocationConfig{files}},
	})
	for _, c := range []struct {
		host, path string
		want       int
	}{
		// Controls: ordinary addresses, and files UWAS itself serves.
		{"git.test", "/me/repo", 200}, {"static.test", "/index.html", 200}, {"git.test", "/files/a.txt", 200},
		{"static.test", "/package.json", 403}, {"static.test", "/.env", 403}, {"static.test", "/app/../.env", 403},
		{"git.test", "/files/package.json", 403}, {"git.test", "/x/../files/package.json", 403},
		{"unknown.test", "/package.json", 403},
		{"git.test", "/me/repo/src/branch/main/package.json", 200},
		{"git.test", "/me/repo/src/branch/main/.gitignore", 200},
		{"git.test", "/me/repo/src/branch/main/vendor/autoload.php", 200},
		{"git.test", "/me/repo/src/branch/main/wp-config.php.bak", 200},
		{"static.test", "/app/package.json", 200},
	} {
		if got := proxiedPathsGet(s, c.host, c.path, "Mozilla/5.0"); got != c.want {
			t.Errorf("%s%s: %d, want %d", c.host, c.path, got, c.want)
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
			if got := proxiedPathsGet(s, "shop.test", "/index.html", ua); got != want {
				t.Errorf("%s, User-Agent %q: %d, want %d", when, ua, got, want)
			}
		}
	}
	check("default", 200)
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
