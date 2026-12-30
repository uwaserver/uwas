package migrate

import (
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"gopkg.in/yaml.v3"
)

// F73854: a site whose "location /" redirects lost the redirects of its other
// locations without a warning; their visitors went to the main target.
func TestRedirectSiteKeepsRedirectsOfOtherLocations(t *testing.T) {
	convert := func(body string) config.Domain {
		t.Helper()
		out, _, err := NginxToYAMLWithWarnings(strings.NewReader("server { server_name site.test; " + body + " }"))
		if err != nil {
			t.Fatal(err)
		}
		var cfg config.Config
		if err := yaml.Unmarshal([]byte(out), &cfg); err != nil || len(cfg.Domains) != 1 {
			t.Fatal(err, out)
		}
		return cfg.Domains[0]
	}
	const old = "location /old/ { return 301 https://legacy.test/a; } "

	d := convert(old + "location / { return 302 https://new.test$request_uri; }")
	if d.Type != "redirect" || d.Redirect.Target != "https://new.test" {
		t.Fatalf("site = %+v", d.Redirect)
	}
	if len(d.Locations) != 1 || d.Locations[0].Match != "/old/" ||
		d.Locations[0].Redirect != "https://legacy.test/a" || d.Locations[0].RedirectCode != 301 {
		t.Errorf("locations = %+v, want the redirect of /old/", d.Locations)
	}

	// nginx answers a server-level return before it looks at any location.
	if d := convert(old + "return 302 https://new.test;"); len(d.Locations) != 0 {
		t.Errorf("server-level return: locations = %+v, want none", d.Locations)
	}
}
