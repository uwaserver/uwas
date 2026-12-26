package htaccess

import (
	"strings"
	"testing"
)

// F72769: "RedirectMatch 404 /\.git" is the usual way to hide a path. The status
// was read as the pattern and the pattern as the target, so the rule never
// matched the path it protects (and redirected URLs containing "404" to it).
func TestRedirectErrorStatusRefusesPath(t *testing.T) {
	cases := []struct {
		name, src, path string
		ok              bool
		status          int
		loc             string
	}{
		{"match 404", "RedirectMatch 404 /\\.git\n", "/.git/config", true, 404, ""},
		{"match 403", "RedirectMatch 403 ^/private/\n", "/private/a.txt", true, 403, ""},
		{"redirect 404 prefix", "Redirect 404 /old\n", "/old/page", true, 404, ""},
		{"redirect 451", "Redirect 451 /law\n", "/law", true, 451, ""},
		{"redirect 503", "Redirect 503 /\n", "/any", true, 503, ""},
		{"other path unaffected", "RedirectMatch 404 /\\.git\n", "/index.html", false, 0, ""},
		{"status is not a pattern", "RedirectMatch 404 /\\.git\n", "/page-404", false, 0, ""},
		{"path plus target", "Redirect /404 /missing\n", "/404", true, 302, "/missing"},
		{"numeric redirect", "Redirect 301 /a /b\n", "/a", true, 301, "/b"},
		{"error status with a target stays inert", "Redirect 404 /a /b\n", "/a", false, 0, ""},
		{"gone with a target", "Redirect 410 /a /b\n", "/a", true, 410, "/b"},
		{"below range is no status", "RedirectMatch 299 /b\n", "/299", true, 302, "/b"},
		{"above range is no status", "RedirectMatch 600 /b\n", "/600", true, 302, "/b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds, err := Parse(strings.NewReader(c.src))
			if err != nil {
				t.Fatal(err)
			}
			loc, status, ok := MatchRedirect(Convert(ds).Redirects[0], c.path)
			if ok != c.ok || status != c.status || loc != c.loc {
				t.Errorf("%q on %s = (%q, %d, %v), want (%q, %d, %v)", strings.TrimSpace(c.src), c.path, loc, status, ok, c.loc, c.status, c.ok)
			}
		})
	}
}
