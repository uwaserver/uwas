package cli

import (
	"strings"
	"testing"
)

// F73720: a site whose PHP is switched on outside its VirtualHost became a
// static one, which refuses every .php file, and nothing said so.
func TestApachePHPOutsideTheVHost(t *testing.T) {
	handler := func(v string) string { return "<FilesMatch \\.php$>\nSetHandler " + v + "\n</FilesMatch>\n" }
	for name, c := range map[string]struct{ before, fpm string }{
		"mod_php":        {handler("application/x-httpd-php"), ""},
		"AddType":        {"AddType application/x-httpd-php .php\n", ""},
		"FPM":            {handler(`"proxy:unix:/run/php/fpm.sock|fcgi://localhost"`), "unix:/run/php/fpm.sock"},
		"this directory": {"<Directory /srv>\nAddHandler application/x-httpd-php .php\n</Directory>\n", ""},
	} {
		d, out := apacheSite(t, c.before, "*:80", "")
		if d.Type != "php" || c.fpm != "" && d.PHP.FPMAddress != c.fpm {
			t.Errorf("%s: type %s, FPM %q\n%s", name, d.Type, d.PHP.FPMAddress, out)
		}
	}
	for name, before := range map[string]string{
		"nothing":           "",
		"another directory": "<Directory /srv/other>\nAddHandler application/x-httpd-php .php\n</Directory>\n",
		"source viewer":     "AddType application/x-httpd-php-source .phps\n",
		"switched off":      "php_admin_flag engine off\n",
	} {
		d, out := apacheSite(t, before, "*:80", "")
		if d.Type != "static" || !strings.Contains(out, "# NOTE: a.test becomes a static site") {
			t.Errorf("control %s: type %s\n%s", name, d.Type, out)
		}
	}
	if d, out := apacheSite(t, handler("application/x-httpd-php"), "*:80", "ProxyPass / http://127.0.0.1:3/"); d.Type != "proxy" || strings.Contains(out, "NOTE") {
		t.Errorf("control proxy: type %s\n%s", d.Type, out)
	}
}

// F73721: ${NAME} of a Define went into the file as written.
func TestApacheDefineIsResolved(t *testing.T) {
	before := "Define BASE /srv\nDefine ROOT \"${BASE}/shop\"\ndefine PORT 3000\n"
	out, cfg, err := apacheConvert(t, before+"<VirtualHost *:80>\nDefine NAME shop.test\nServerName ${NAME}\nServerAlias www.${NAME}\nDocumentRoot ${ROOT}\nProxyPass /api http://127.0.0.1:${PORT}/\n</VirtualHost>\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	d := cfg.Domains[0]
	if d.Host != "shop.test" || d.Root != "/srv/shop" || len(d.Aliases) != 1 || d.Aliases[0] != "www.shop.test" ||
		len(d.Locations) != 1 || d.Locations[0].ProxyPass != "http://127.0.0.1:3000" || strings.Contains(out, "WARNING") {
		t.Errorf("%+v\n%s", d, out)
	}
	if out := convertApacheForTest(t, "DocumentRoot ${ELSEWHERE}/a\n"); !strings.Contains(out, "WARNING") || !strings.Contains(out, "${ELSEWHERE}/a: the variable is not defined") {
		t.Errorf("an unknown variable is not reported\n%s", out)
	}
}

// F73722: two VirtualHosts of one name with different content became one site
// without a word, and two different applications behind them one load balancer.
func TestApacheDifferentVHostsOfOneNameAreReported(t *testing.T) {
	pair := func(a, b string) (string, int) {
		out, cfg, err := apacheConvert(t, "<VirtualHost *:80>\nServerName a.test\n"+a+"\n</VirtualHost>\n<VirtualHost *:8080>\nServerName a.test\n"+b+"\n</VirtualHost>\n")
		if err != nil || len(cfg.Domains) != 1 {
			t.Fatalf("%s | %s: %v\n%s", a, b, err, out)
		}
		return out, len(cfg.Domains[0].Proxy.Upstreams)
	}
	root := "DocumentRoot /srv/a\n"
	for _, c := range [][2]string{
		{root, "DocumentRoot /srv/b"},
		{"ProxyPass / http://127.0.0.1:1/", "ProxyPass / http://127.0.0.1:2/"},
		{root + "ProxyPass /x http://127.0.0.1:1/", root + "ProxyPass /x http://127.0.0.1:2/"},
	} {
		out, n := pair(c[0], c[1])
		if n > 1 || !strings.Contains(out, "a.test: <VirtualHost *:8080>") {
			t.Errorf("%q: %d upstreams\n%s", c, n, out)
		}
	}
	for _, c := range [][2]string{
		{root, "DocumentRoot /srv/a/"},
		{"ProxyPass / http://127.0.0.1:1/", "ProxyPass / http://127.0.0.1:1/"},
		{"", root + "ProxyPass / http://127.0.0.1:1/"},
	} {
		if out, _ := pair(c[0], c[1]); strings.Contains(out, "WARNING") {
			t.Errorf("control %q:\n%s", c, out)
		}
	}
}

// F73723: "Require all granted", in every Apache 2.4 site, was reported as a
// protection the site loses; real ones drowned among such lines.
func TestApacheOpenAccessIsNoLostProtection(t *testing.T) {
	const lost = "NOT protected by it"
	dir := func(body string) string { return "<Directory /srv/a>\n" + body + "\n</Directory>" }
	for _, body := range []string{
		dir("Options -Indexes\nAllowOverride None\nRequire all granted"),
		dir("Order allow,deny\nAllow from all"),
		dir("Order deny,allow\nAllow from all"),
		"<FilesMatch \\.php$>\nSetHandler application/x-httpd-php\n</FilesMatch>",
		"<Location /api>\nProxyPass http://127.0.0.1:3/\nRequire all granted\n</Location>",
	} {
		if _, out := apacheSite(t, "", "*:80", body); strings.Contains(out, lost) {
			t.Errorf("%s\nreported:\n%s", body, out)
		}
	}
	for body, want := range map[string]string{
		dir("Require all denied"):                      "Require all denied",
		dir("Require ip 10.0.0.0/8"):                   "<Directory /srv/a>",
		dir("Order allow,deny"):                        "Order allow,deny",
		dir("Order allow,deny\nAllow from 10.0.0.0/8"): "Order allow,deny",
		dir("Order deny,allow\nDeny from all"):         "Deny from all",
		dir("<RequireAll>\nRequire all granted\nRequire not ip 1.2.3.4\n</RequireAll>"): "Require not ip 1.2.3.4",
		dir("<RequireNone>\nRequire all granted\n</RequireNone>"):                       "<RequireNone>",
		dir("SetHandler server-status"):                                                 "<Directory /srv/a>",
		dir("Require all granted\n<Limit PUT>\nDeny from all\n</Limit>"):                "<Limit PUT>",
	} {
		if _, out := apacheSite(t, "", "*:80", body); !strings.Contains(out, lost+": a.test: "+want) {
			t.Errorf("control %s\nwant %q reported:\n%s", body, want, out)
		}
	}
}

// F73724: PHP switched off for an upload directory was dropped, so an uploaded
// script ran after the migration.
func TestApachePHPSwitchedOffIsReported(t *testing.T) {
	for _, off := range []string{"php_admin_flag engine off", "php_flag engine 0", "RemoveHandler .php .phtml", "RemoveType .php"} {
		d, out := apacheSite(t, "", "*:80", "AddType application/x-httpd-php .php\n<Directory /srv/a/uploads>\n"+off+"\n</Directory>")
		if d.Type != "php" || !strings.Contains(out, "NOT protected by it: a.test: "+off) {
			t.Errorf("%s: type %s\n%s", off, d.Type, out)
		}
	}
	if d, out := apacheSite(t, "", "*:80", "php_admin_flag engine off"); d.Type != "static" {
		t.Errorf("off for the whole site: type %s\n%s", d.Type, out)
	}
	if d, out := apacheSite(t, "", "*:80", "php_admin_flag engine on"); d.Type != "php" || strings.Contains(out, "WARNING") {
		t.Errorf("control: type %s\n%s", d.Type, out)
	}
}
