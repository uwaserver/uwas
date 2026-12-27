package static

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/router"
)

func resolveIn(t *testing.T, d *config.Domain, uri string, index []string) string {
	t.Helper()
	ctx := router.AcquireContext(httptest.NewRecorder(), httptest.NewRequest("GET", uri, nil))
	defer router.ReleaseContext(ctx)
	ctx.IndexFiles = index
	if !ResolveRequest(ctx, d) {
		return ""
	}
	rel, _ := filepath.Rel(d.Root, ctx.ResolvedPath)
	return "/" + filepath.ToSlash(rel)
}

func writeTree(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(root, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// F73031: docs/SPECIFICATION.md 8.3 — /blog/index.php/posts/123 runs
// /blog/index.php with PATH_INFO /posts/123. Only the root index.php worked;
// any other script's extra path ended in the root front controller.
func TestScriptWithPathInfoResolvesToThatScript(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "index.php", "blog/index.php", "pluginfile.php", "dir.php/real.php", "admin.php", "note.txt")
	outside := t.TempDir()
	writeTree(t, outside, "evil.php")
	if err := os.Symlink(filepath.Join(outside, "evil.php"), filepath.Join(root, "link.php")); err != nil {
		t.Fatal(err)
	}
	php := &config.Domain{Type: "php", Root: root}
	guarded := &config.Domain{Type: "php", Root: root, Locations: []config.LocationConfig{{Match: `~ ^/admin\.php$`}}}
	refused := &config.Domain{Type: "php", Root: root, Rewrites: []config.RewriteRule{{Match: `^/admin\.php$`}}}
	assets := &config.Domain{Type: "php", Root: root, Locations: []config.LocationConfig{{Match: `~ \.(png|css)$`}}}
	forced := &config.Domain{Type: "php", Root: root, TryFiles: []string{"/index.php"}}
	st := &config.Domain{Type: "static", Root: root}
	cases := []struct {
		d         *config.Domain
		uri, want string
	}{
		{php, "/blog/index.php/posts/123", "/blog/index.php"},
		{php, "/pluginfile.php/5/logo.png", "/pluginfile.php"},
		{php, "/index.php/a/b", "/index.php"},
		{php, "/dir.php/real.php", "/dir.php/real.php"},
		{php, "/dir.php/real.php/x", "/dir.php/real.php"},
		{php, "/missing.php/x", "/index.php"},
		{php, "/note.txt/x", "/index.php"},
		{php, "/link.php/x", "/index.php"},
		{php, "/admin.php/", "/index.php"}, // a bare slash stays F62300's case
		{php, "/admin.php/x", "/admin.php"},
		// A rule for exactly the script must not be stepped around.
		{guarded, "/admin.php/x", "/index.php"},
		{refused, "/admin.php/x", "/index.php"},
		{assets, "/pluginfile.php/5/logo.png", "/pluginfile.php"},
		{forced, "/pluginfile.php/x", "/index.php"},
		{st, "/pluginfile.php/x", ""},
	}
	for _, c := range cases {
		if got := resolveIn(t, c.d, c.uri, nil); got != c.want {
			t.Errorf("%s (%s): resolved %q, want %q", c.uri, c.d.Type, got, c.want)
		}
	}
}

// F73033: a DirectoryIndex name that starts with "/" is a path from the
// document root (mod_dir), the usual fallback for directories without an index.
func TestDirectoryIndexAbsolutePath(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "index.html", "a/index.html", "b/file.txt", "fallback/index.html")
	d := &config.Domain{Type: "static", Root: root}
	list := []string{"index.html", "/fallback/index.html"}
	for uri, want := range map[string]string{"/a/": "/a/index.html", "/b/": "/fallback/index.html", "/": "/index.html"} {
		if got := resolveIn(t, d, uri, list); got != want {
			t.Errorf("%s: resolved %q, want %q", uri, got, want)
		}
	}
	for _, name := range []string{"/../../etc/passwd", "/missing.html", "/"} {
		if got := resolveIn(t, d, "/b/", []string{name}); got != "" {
			t.Errorf("DirectoryIndex %s: resolved %q, want nothing", name, got)
		}
	}
	// index_files of the domain config stay names inside the directory.
	d.IndexFiles = []string{"/file.txt"}
	if got := resolveIn(t, d, "/b/", nil); got != "/b/file.txt" {
		t.Errorf("index_files: resolved %q", got)
	}
}
