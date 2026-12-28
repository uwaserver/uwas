package migrate

import (
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/pathmatch"
)

// locationFor returns the first location UWAS would use for path.
func locationFor(d config.Domain, path string) config.LocationConfig {
	for _, l := range d.Locations {
		if pathmatch.Location(path, l.Match) {
			return l
		}
	}
	return config.LocationConfig{}
}

// F73290: an application with a second backend for some paths became one
// load-balanced pool, so half of the page requests went to the API and half of
// the API calls to the frontend.
func TestNginxSecondBackendKeepsItsPath(t *testing.T) {
	for name, c := range map[string]struct{ ng, main string }{
		"location /": {`server { server_name a.test;
 location / { proxy_pass http://127.0.0.1:3000; }
 location /api/ { proxy_pass http://127.0.0.1:4000; }
}`, "http://127.0.0.1:3000"},
		"api first": {`server { server_name a.test;
 location /api/ { proxy_pass http://127.0.0.1:4000; }
 location / { proxy_pass http://127.0.0.1:3000; }
}`, "http://127.0.0.1:3000"},
		"named location": {`server { server_name a.test;
 root /var/www/a;
 location / { try_files $uri @app; }
 location @app { proxy_pass http://127.0.0.1:3000; }
 location /api/ { proxy_pass http://127.0.0.1:4000; }
}`, "http://127.0.0.1:3000"},
	} {
		_, _, cfg, err := nginxLoad(t, strings.Replace(c.ng, "server { ", "server {\n", 1))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		d := cfg.Domains[0]
		if d.Type != "proxy" || len(d.Proxy.Upstreams) == 0 {
			t.Fatalf("%s: control: type %q", name, d.Type)
		}
		t.Log("CONTROL OK: the site is a proxy")
		if a := addrs(d); len(a) != 1 || a[0] != c.main || locationFor(d, "/api/x").ProxyPass != "http://127.0.0.1:4000" {
			t.Errorf("%s: EXPECTED: / to %s, /api/ to :4000\nACTUAL: one pool %v, locations %+v\nPROBLEM CONFIRMED", name, c.main, a, d.Locations)
		}
	}
}

// Files nginx serves itself beside a proxied "/" went to the application.
func TestNginxStaticLocationBesideProxiedRoot(t *testing.T) {
	_, _, cfg, err := nginxLoad(t, `server {
 server_name a.test;
 root /var/www/a;
 location / { proxy_pass http://127.0.0.1:3000; }
 location /static/ { expires 30d; }
 location /media/ { try_files $uri @x; }
 location ~ /\.ht { deny all; }
}`)
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Domains[0]
	if got := locationFor(d, "/static/a.css").Root; got != "/var/www/a/static" {
		t.Errorf("EXPECTED: /static/ from /var/www/a/static\nACTUAL: %q (%+v)\nPROBLEM CONFIRMED", got, d.Locations)
	}
	if len(d.Locations) != 1 {
		t.Errorf("control: only /static/ is served from files: %+v", d.Locations)
	}
}

// F73291: nginx picks the longest prefix, UWAS the first match in the list, so
// a location inside a proxied path never applied.
func TestNginxLongerLocationWins(t *testing.T) {
	_, _, cfg, err := nginxLoad(t, `server {
 server_name a.test;
 root /var/www/a;
 location /app/ { proxy_pass http://127.0.0.1:3000; }
 location /app/static/ { alias /srv/static/; }
 location /app/v2/ { proxy_pass http://127.0.0.1:4000; }
 location /app/old/ { return 301 /new/; }
 location = /app/ping { proxy_pass http://127.0.0.1:5000; }
 location ~ ^/app/ws { proxy_pass http://127.0.0.1:6000; }
 location ^~ /app/raw/ { proxy_pass http://127.0.0.1:7000; }
}`)
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Domains[0]
	if locationFor(d, "/app/x").ProxyPass != "http://127.0.0.1:3000" {
		t.Fatalf("control: %+v", d.Locations)
	}
	t.Log("CONTROL OK: /app/ goes to its backend")
	for path, want := range map[string]string{
		"/app/v2/x":     "http://127.0.0.1:4000",
		"/app/ping":     "http://127.0.0.1:5000",
		"/app/ws":       "http://127.0.0.1:6000",
		"/app/raw/x":    "http://127.0.0.1:7000",
		"/app/old/x":    "/new/",
		"/app/static/x": "/srv/static",
	} {
		l := locationFor(d, path)
		if got := l.ProxyPass + l.Redirect + l.Root; got != want {
			t.Errorf("EXPECTED: %s -> %s\nACTUAL: %s\nPROBLEM CONFIRMED", path, want, got)
		}
	}
}

// F73292: "return 403/404" closes a path in nginx; the migrated site served it
// and nothing said so.
func TestNginxReturnedErrorClosesThePath(t *testing.T) {
	out, warns, cfg, err := nginxLoad(t, `server {
 server_name a.test;
 root /var/www/a;
 location /private/ { return 403; }
 location /control/ { deny all; }
 location ~ /\.git { return 404; }
 location = /install { return 404; }
 location /ok/ { return 200 "ok"; }
}`)
	if err != nil {
		t.Fatal(err)
	}
	bp := strings.Join(cfg.Domains[0].Security.BlockedPaths, " ")
	if !strings.Contains(bp, "/control/") {
		t.Fatalf("control: deny all lost\n%s", out)
	}
	t.Log("CONTROL OK: deny all is carried over")
	w := strings.Join(warns, "\n")
	if bp != "/private/ /control/" || !strings.Contains(w, `/\.git`) || !strings.Contains(w, "/install") || strings.Contains(w, "/ok/") {
		t.Errorf("EXPECTED: /private/ blocked, /.git and /install reported\nACTUAL: blocked=%q warnings=%q\nPROBLEM CONFIRMED", bp, w)
	}
}

const tlsServer = `server {
 server_name shop.test www.shop.test;
 root /var/www/shop;
 listen 443 ssl; # managed by Certbot
}
`

// F73293: certbot leaves a second server for port 80 that only redirects. It
// became a second site with the same name and the new config did not load.
func TestNginxCertbotRedirectServerIsMerged(t *testing.T) {
	_, _, cfg, err := nginxLoad(t, tlsServer)
	if err != nil || len(cfg.Domains) != 1 {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK: the TLS server alone loads")
	for name, plain := range map[string]string{
		"certbot": `server {
    if ($host = www.shop.test) {
        return 301 https://$host$request_uri;
    } # managed by Certbot
    if ($host = shop.test) {
        return 301 https://$host$request_uri;
    } # managed by Certbot
    listen 80;
    server_name shop.test www.shop.test;
    return 404; # managed by Certbot
}`,
		// F73294: the redirect of older configs, written as a rewrite.
		"rewrite": `server {
 listen 80;
 server_name shop.test www.shop.test;
 rewrite ^ https://$server_name$request_uri? permanent;
}`,
	} {
		for _, src := range []string{tlsServer + plain, plain + "\n" + tlsServer} {
			out, _, cfg, err := nginxLoad(t, src)
			if err != nil || len(cfg.Domains) != 1 || cfg.Domains[0].Root != "/var/www/shop" {
				t.Errorf("%s: EXPECTED: one site shop.test that loads\nACTUAL: err=%v\n%s\nPROBLEM CONFIRMED", name, err, out)
			}
		}
	}
	// Control: a server without content whose name nobody else has stays.
	if _, _, cfg, err := nginxLoad(t, tlsServer+"server {\n server_name other.test;\n return 404;\n}\n"); err != nil || len(cfg.Domains) != 2 {
		t.Errorf("control: unrelated server dropped: %v", err)
	}
}

// F73294: rewrite rules were left out without a word.
func TestNginxRewriteIsConvertedOrReported(t *testing.T) {
	for _, c := range []struct{ rule, target string }{
		{"rewrite ^/(.*)$ https://new.test/$1 permanent;", "https://new.test"},
		{"rewrite ^(.*)$ https://new.test$1 permanent;", "https://new.test"},
		{"return 301 https://new.test$request_uri;", "https://new.test"}, // control
	} {
		out, _, cfg, err := nginxLoad(t, "server {\n server_name a.test;\n "+c.rule+"\n}\n")
		if err != nil || cfg.Domains[0].Type != "redirect" || cfg.Domains[0].Redirect.Target != c.target ||
			!cfg.Domains[0].Redirect.PreservePath || cfg.Domains[0].Redirect.Status != 301 {
			t.Errorf("%s\nEXPECTED: redirect to %s with the path\nACTUAL: err=%v\n%s\nPROBLEM CONFIRMED", c.rule, c.target, err, out)
		}
	}
	for _, body := range []string{
		"rewrite ^/old/(.*)$ /new/$1 permanent;",
		"location /shop/ {\n rewrite ^/shop/(.*)$ /index.php?q=$1 last;\n }",
	} {
		_, warns, cfg, err := nginxLoad(t, "server {\n server_name a.test;\n root /a;\n "+body+"\n}\n")
		if err != nil || cfg.Domains[0].Type != "static" {
			t.Fatalf("control: %v", err)
		}
		if !strings.Contains(strings.Join(warns, "\n"), "rewrite ^/") {
			t.Errorf("EXPECTED: %q reported\nACTUAL: %q\nPROBLEM CONFIRMED", body, warns)
		}
	}
}
