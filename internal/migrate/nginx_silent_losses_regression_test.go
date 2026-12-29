package migrate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// convertLoaded converts src and loads the result as UWAS would.
func convertLoaded(t *testing.T, src string) ([]config.Domain, string) {
	t.Helper()
	out, warnings, err := NginxToYAMLWithWarnings(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(p, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Errorf("the converted file does not load: %v\n%s", err, out)
		return nil, strings.Join(warnings, "\n")
	}
	return cfg.Domains, strings.Join(warnings, "\n")
}

const nginxSite = "server { listen 80; server_name a.test; root /srv/a; "

// F73672, F73673: a modifier without a space and a path in quotes were read as
// part of the path, so what the location closed was open, without a warning.
func TestNginxLocationWithGluedModifierOrQuotes(t *testing.T) {
	d, w := convertLoaded(t, nginxSite+`location ^~ /c/ { deny all; } location ^~/priv/ { deny all; } location "/q/" { deny all; }
location ~/\.ht { deny all; } location ~*\.sql$ { deny all; } location =/x { return 301 /y; }
location ~\.php$ { fastcgi_pass 127.0.0.1:9000; } location ~ "^/v[0-9]{2}/" { proxy_pass http://127.0.0.1:3; } }`)
	if len(d) != 1 {
		t.Fatal(d)
	}
	if got := d[0].Security.BlockedPaths; !slices.Contains(got, "/c/") {
		t.Fatalf("control: blocked %q", got)
	} else if !slices.Equal(got, []string{"/c/", "/priv/", "/q/"}) {
		t.Errorf("blocked_paths %q, want /c/, /priv/ and /q/", got)
	}
	for _, want := range []string{`~ /\.ht: deny all`, `~* \.sql$: deny all`} {
		if !strings.Contains(w, want) {
			t.Errorf("no warning about %q:\n%s", want, w)
		}
	}
	var got []string
	for _, l := range d[0].Locations {
		got = append(got, l.Match+" "+l.ProxyPass+l.Redirect)
	}
	if want := []string{"~^/x$ /y", "~^/v[0-9]{2}/ http://127.0.0.1:3"}; !slices.Equal(got, want) {
		t.Errorf("locations %q, want %q", got, want)
	}
	if d[0].Type != "php" || d[0].PHP.FPMAddress != "127.0.0.1:9000" {
		t.Errorf("type %s, FPM %q", d[0].Type, d[0].PHP.FPMAddress)
	}
}

// F73674, F73675, F73676, F73677: what kept visitors out, or answered them, went
// missing without a word.
func TestNginxReportsWhatItCannotCarry(t *testing.T) {
	if _, w := convertLoaded(t, nginxSite+"ssl_verify_client off; listen [::]:80; }"); w != "" {
		t.Fatalf("control: %s", w)
	}
	for src, want := range map[string]string{
		nginxSite + "ssl_client_certificate /ca.pem; ssl_verify_client on; }":                               "ssl_verify_client on",
		"http {\n map $a $b { default 0; }\n auth_basic x;\n" + nginxSite + "}\n}":                          "http auth_basic x",
		"events { worker_connections 1; }\nhttp { deny all; " + nginxSite + "} }":                           "http deny all",
		"server { listen 127.0.0.1:8080; listen [::1]:8080; server_name a.test; root /srv/a; }":             "only this machine",
		"server { listen unix:/run/n.sock; server_name a.test; root /srv/a; }":                              "only this machine",
		nginxSite + "location / { include uwsgi_params; uwsgi_pass unix:/run/u.sock; } }":                   "uwsgi_pass unix:/run/u.sock",
		nginxSite + "location /g { grpc_pass grpc://127.0.0.1:50051; } }":                                   "grpc_pass grpc://127.0.0.1:50051",
		nginxSite + "location /b/ { proxy_pass http://$app; } }":                                            "uses a variable",
		"server { listen 127.0.0.1:80; listen 10.0.0.1:80; server_name a.test; root /a; auth_basic x; }":    "auth_basic x",
		"map $x $y { allow 1; }\n" + nginxSite + "location /z { return 403; } location ~ x { deny all; } }": "deny all",
	} {
		_, w := convertLoaded(t, src)
		if !strings.Contains(w, want) || strings.Contains(w, "http allow") || (strings.Contains(src, "10.0.0.1") && strings.Contains(w, "only this machine")) {
			t.Errorf("%s\nwarnings %q, want one about %q", src, w, want)
		}
	}
}

// F73678: the usual pair of servers for port 80 and 443 became two domains of one
// name, and UWAS refused the whole file.
func TestNginxPortPairIsOneDomain(t *testing.T) {
	const tls = "listen 443 ssl; "
	d, w := convertLoaded(t, "server { listen 80; server_name a.test www.a.test; root /srv/a; }\nserver { "+tls+"server_name a.test www.a.test; root /srv/a; }")
	if len(d) != 1 || d[0].Host != "a.test" || d[0].SSL.Mode != "auto" || len(d[0].Aliases) != 1 || w != "" {
		t.Errorf("domains %+v, warnings %q; want one with TLS", d, w)
	}
	// The name only one of them has stays, and other settings are reported.
	d, w = convertLoaded(t, "server { "+tls+"server_name a.test; root /srv/a; }\nserver { listen 80; server_name a.test old.test; root /srv/b; }")
	if len(d) != 2 || d[1].Host != "old.test" || d[1].Root != "/srv/b" || !strings.Contains(w, "a.test: another server") {
		t.Errorf("domains %+v, warnings %q", d, w)
	}
}

// F73679: "set $app …; proxy_pass http://$app;" made the variable's name the
// address of the backend.
func TestNginxProxyPassVariables(t *testing.T) {
	d, w := convertLoaded(t, "server { listen 80; server_name a.test; set $app 127.0.0.1:3000; set $url http://$app;\n"+
		"location /api/ { set $api 127.0.0.1:4000; proxy_pass http://${api}/; } location / { proxy_pass $url$request_uri; } }")
	if len(d) != 1 || len(d[0].Proxy.Upstreams) != 1 || len(d[0].Locations) != 1 || w != "" {
		t.Fatalf("domains %+v, warnings %q", d, w)
	}
	if got := d[0].Proxy.Upstreams[0].Address; got != "http://127.0.0.1:3000" {
		t.Errorf("upstream %q", got)
	}
	if l := d[0].Locations[0]; l.ProxyPass != "http://127.0.0.1:4000" || !l.StripPrefix {
		t.Errorf("location %+v", l)
	}
	if _, w = convertLoaded(t, "server { listen 80; server_name a.test; set $p 1; set $p 2; location / { proxy_pass http://h$p; } }"); !strings.Contains(w, "uses a variable") {
		t.Errorf("a variable with two values: warnings %q", w)
	}
}

func TestNginxBracedRequestURI(t *testing.T) {
	d, warnings := convertLoaded(t, "server { listen 80; server_name a.test; location / { proxy_pass http://127.0.0.1:3000${request_uri}; } }")
	if len(d) != 1 || len(d[0].Proxy.Upstreams) != 1 || d[0].Proxy.Upstreams[0].Address != "http://127.0.0.1:3000" || warnings != "" {
		t.Fatalf("domains %+v, warnings %q", d, warnings)
	}
}
