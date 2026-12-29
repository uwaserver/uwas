package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// convertAndLoad runs "uwas migrate nginx" on src and loads its output as a
// server would.
func convertAndLoad(t *testing.T, src string) (*config.Config, []string) {
	t.Helper()
	out, warnings, err := NginxToYAMLWithWarnings(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(p, []byte("global:\n  web_root: /srv\n"+out), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Errorf("PROBLEM CONFIRMED: the converted config does not load\nEXPECTED: no error\nACTUAL: %v", err)
		return &config.Config{}, warnings
	}
	return cfg, warnings
}

// F73180: nginx variables other than $request_uri stayed in the redirect target
// and visitors were sent to "$scheme://example.com".
func TestNginxRedirectTargetVariables(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"control", "server { listen 80; server_name www.example.com; return 301 https://example.com$request_uri; }", "https://example.com"},
		{"scheme http", "server { listen 80; server_name www.example.com; return 301 $scheme://example.com$request_uri; }", "http://example.com"},
		{"plain port containing 443", "server { listen 14430; server_name www.example.com; return 301 $scheme://example.com$request_uri; }", "http://example.com"},
		{"scheme https", "server { listen 80; listen 443 ssl; server_name www.example.com; return 301 $scheme://example.com$request_uri; }", "https://example.com"},
		{"host", "server { listen 80; server_name example.com; return 301 https://$host$request_uri; }", "https://example.com"},
		{"host with www", "server { listen 80; server_name example.com www.example.com; return 301 https://$host$request_uri; }", "https://example.com"},
		{"server_name", "server { listen 80; server_name example.com other.example; return 301 https://$server_name$request_uri; }", "https://example.com"},
		{"args", "server { listen 80; server_name www.example.com; return 301 https://example.com$uri$is_args$args; }", "https://example.com"},
		{"location", "server {\n listen 80;\n server_name example.com;\n location / {\n return 301 https://$host$request_uri;\n }\n}", "https://example.com"},
	} {
		cfg, warnings := convertAndLoad(t, c.src)
		if len(cfg.Domains) != 1 {
			t.Fatalf("%s: %d domains", c.name, len(cfg.Domains))
		}
		r := cfg.Domains[0].Redirect
		if r.Target != c.want || !r.PreservePath || len(warnings) != 0 {
			if c.name == "control" {
				t.Fatalf("control: %+v", r)
			}
			t.Errorf("%s\nEXPECTED: %s\nACTUAL: %s (preserve_path %v, warnings %q)\nPROBLEM CONFIRMED", c.name, c.want, r.Target, r.PreservePath, warnings)
		}
		if c.name == "control" {
			t.Log("CONTROL OK")
		}
	}
	// What cannot be resolved is reported.
	for _, src := range []string{
		"server { listen 80; server_name a.example b.example; return 301 https://$host$request_uri; }",
		"server { listen 80; server_name a.example; return 301 https://$backend$request_uri; }",
	} {
		_, warnings := convertAndLoad(t, src)
		if !strings.Contains(strings.Join(warnings, "\n"), "return 301") {
			t.Errorf("EXPECTED: a warning about the target\nACTUAL: %q\nPROBLEM CONFIRMED", warnings)
		}
	}
}

// F73181: "return 308" (or 307) for the whole site became an empty static site.
func TestNginxPermanentRedirectCodes(t *testing.T) {
	for _, code := range []int{301, 302, 307, 308} {
		for _, form := range []string{"return CODE https://example.com$request_uri;", "location / {\nreturn CODE https://example.com$request_uri;\n}"} {
			ret := strings.Replace(form, "CODE", map[int]string{301: "301", 302: "302", 307: "307", 308: "308"}[code], 1)
			cfg, _ := convertAndLoad(t, "server {\nlisten 80;\nserver_name www.example.com;\n"+ret+"\n}")
			d := cfg.Domains[0]
			if d.Type != "redirect" || d.Redirect.Status != code || d.Redirect.Target != "https://example.com" {
				if code == 301 {
					t.Fatalf("control: %+v", d.Redirect)
				}
				t.Errorf("EXPECTED: redirect %d\nACTUAL: type %s, %+v\nPROBLEM CONFIRMED", code, d.Type, d.Redirect)
			}
		}
		if code == 301 {
			t.Log("CONTROL OK")
		}
	}
}

// F73182: a site's plain-HTTP redirect was only dropped when its first name was
// the first name of the HTTPS server; otherwise the converted config did not
// load ("duplicate host").
func TestNginxHTTPRedirectNamesServedElsewhere(t *testing.T) {
	const site = "server { listen 443 ssl; server_name example.com www.example.com; root /srv/x; }\n"
	hosts := func(cfg *config.Config) string {
		var out []string
		for _, d := range cfg.Domains {
			out = append(out, d.Type+":"+strings.Join(append([]string{d.Host}, d.Aliases...), ","))
			if d.CanonicalHost != "" {
				out[len(out)-1] += "/" + d.CanonicalHost
			}
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ name, src, want string }{
		{"control", "server { listen 80; server_name example.com www.example.com; return 301 https://example.com$request_uri; }\n" + site,
			"static:example.com,www.example.com"},
		{"other order", "server { listen 80; server_name www.example.com example.com; return 301 https://example.com$request_uri; }\n" + site,
			"static:example.com,www.example.com"},
		{"extra name", "server { listen 80; server_name example.com old.example; return 301 https://example.com$request_uri; }\n" + site,
			"redirect:old.example static:example.com,www.example.com"},
		{"www redirects on both ports", "server { listen 443 ssl; server_name www.example.com; return 301 https://example.com$request_uri; }\n" +
			"server { listen 80; server_name www.example.com example.com; return 301 https://example.com$request_uri; }\n" +
			"server { listen 443 ssl; server_name example.com; root /srv/x; }",
			"static:example.com/apex"},
		{"www redirect without TLS", "server { listen 80; server_name www.example.com; return 301 http://example.com$request_uri; }\n" +
			"server { listen 80; server_name example.com; root /srv/x; }",
			"static:example.com/apex"},
		{"redirect to www", "server { listen 80; server_name example.com; return 301 https://www.example.com$request_uri; }\n" +
			"server { listen 443 ssl; server_name www.example.com; root /srv/x; }",
			"static:www.example.com/www"},
	} {
		cfg, _ := convertAndLoad(t, c.src)
		if got := hosts(cfg); got != c.want {
			if c.name == "control" {
				t.Fatalf("control: %s", got)
			}
			t.Errorf("%s\nEXPECTED: %s\nACTUAL: %s\nPROBLEM CONFIRMED", c.name, c.want, got)
		}
		if c.name == "control" {
			t.Log("CONTROL OK")
		}
	}
}

// F73183: root and index inside "location /", the layout of nginx's own default
// config, were lost without a word and the site had no files.
func TestNginxRootInsideLocationSlash(t *testing.T) {
	loc := func(server, in string) string {
		return "server {\nlisten 80;\nserver_name example.com;\n" + server + "location / {\n" + in + "}\n}"
	}
	for _, c := range []struct{ name, src, root, index string }{
		{"control", loc("root /srv/x;\nindex home.html;\n", ""), "/srv/x", "home.html"},
		{"root and index", loc("", "root /srv/x;\nindex home.html;\n"), "/srv/x", "home.html"},
		{"alias", loc("", "alias /srv/x/;\n"), "/srv/x/", ""},
		{"server root wins", loc("root /srv/y;\n", "try_files $uri =404;\n"), "/srv/y", ""},
		{"php", loc("location ~ \\.php$ {\nroot /srv/x;\nfastcgi_pass 127.0.0.1:9000;\n}\n", "root /srv/x;\nindex index.php;\n"), "/srv/x", "index.php"},
	} {
		cfg, _ := convertAndLoad(t, c.src)
		d := cfg.Domains[0]
		if d.Root != c.root || (c.index != "" && strings.Join(d.IndexFiles, " ") != c.index) {
			if c.name == "control" {
				t.Fatalf("control: %q %q", d.Root, d.IndexFiles)
			}
			t.Errorf("%s\nEXPECTED: root %s, index %s\nACTUAL: root %q, index %q\nPROBLEM CONFIRMED", c.name, c.root, c.index, d.Root, d.IndexFiles)
		}
		if c.name == "control" {
			t.Log("CONTROL OK")
		}
	}
	// A second root for "/" next to the server's own cannot be carried.
	_, warnings := convertAndLoad(t, loc("root /srv/y;\n", "root /srv/x;\n"))
	if !strings.Contains(strings.Join(warnings, "\n"), "/srv/x") {
		t.Errorf("EXPECTED: a warning about /srv/x\nACTUAL: %q\nPROBLEM CONFIRMED", warnings)
	}
}

// F73184: nginx's ".example.com" means example.com and every subdomain; taken
// as a literal host it matched nothing.
func TestNginxLeadingDotServerName(t *testing.T) {
	names := func(sn string) string {
		cfg, _ := convertAndLoad(t, "server { listen 80; server_name "+sn+"; root /srv/x; }")
		return strings.Join(append([]string{cfg.Domains[0].Host}, cfg.Domains[0].Aliases...), " ")
	}
	if got := names("example.com *.example.com"); got != "example.com *.example.com" {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	if got := names(".example.com other.example"); got != "example.com *.example.com other.example" {
		t.Errorf("EXPECTED: example.com *.example.com other.example\nACTUAL: %s\nPROBLEM CONFIRMED", got)
	}
}
