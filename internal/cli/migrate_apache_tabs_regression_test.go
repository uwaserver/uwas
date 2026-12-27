package cli

import (
	"strings"
	"testing"
)

// F73217: Apache separates a directive from its arguments with any white space.
// With a tab, ProxyPass, Redirect and Require were dropped without a word: a
// proxied site became a static one and a restricted site a public one.
// RedirectTemp was dropped with a space too.
func TestApacheMigrationAcceptsTabs(t *testing.T) {
	const src = `<VirtualHost *:80>
ServerName app.test
DocumentRoot /var/www/app
Require ip 10.0.0.0/8
Redirect /old /new
ProxyPass / http://127.0.0.1:3000/
</VirtualHost>
`
	check := func(src string) []string {
		out, cfg, err := apacheConvert(t, src)
		if err != nil {
			t.Fatal(err)
		}
		var bad []string
		if cfg.Domains[0].Type != "proxy" {
			bad = append(bad, "type is "+cfg.Domains[0].Type)
		}
		for _, w := range []string{"10.0.0.0/8", "/old"} {
			if !strings.Contains(out, w) {
				bad = append(bad, w+" not reported")
			}
		}
		return bad
	}
	if bad := check(src); bad != nil {
		t.Fatalf("CONTROL FAILED: %v", bad)
	}
	t.Log("CONTROL OK")
	tabs := strings.NewReplacer("ServerName ", "ServerName\t", "Require ", "Require\t\t", "Redirect ", "Redirect\t", "ProxyPass ", "ProxyPass\t").Replace(src)
	if bad := check(tabs); bad != nil {
		t.Errorf("PROBLEM CONFIRMED (tabs)\nEXPECTED: same result as with spaces\nACTUAL:   %v", bad)
	}
	if bad := check(strings.Replace(src, "Redirect ", "RedirectTemp ", 1)); bad != nil {
		t.Errorf("PROBLEM CONFIRMED (RedirectTemp)\nEXPECTED: reported\nACTUAL:   %v", bad)
	}
}
