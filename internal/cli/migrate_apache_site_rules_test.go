package cli

import (
	"strings"
	"testing"
)

func TestApacheWholeSiteRedirect(t *testing.T) {
	vh := func(port, name, body string) string {
		return "<VirtualHost *:" + port + ">\nServerName " + name + "\n" + body + "\n</VirtualHost>\n"
	}
	for line, code := range map[string]int{
		"Redirect permanent / http://new.test/": 301, "Redirect 301 / http://new.test/": 301, "RedirectPermanent / http://new.test/": 301,
		"Redirect / http://new.test/": 302, "Redirect 308 / http://new.test/": 308,
	} {
		out, cfg, err := apacheConvert(t, vh("80", "old.test", line))
		if err != nil {
			t.Fatalf("%s: %v\n%s", line, err, out)
		}
		d := cfg.Domains[0]
		if d.Type != "redirect" || d.Redirect.Target != "http://new.test" || d.Redirect.Status != code || !d.Redirect.PreservePath || strings.Contains(out, "WARNING") {
			t.Errorf("%s: %+v\n%s", line, d.Redirect, out)
		}
	}
	// No exact translation: still reported.
	for _, line := range []string{"Redirect /old http://new.test/", "Redirect gone /", "Redirect permanent / http://new.test", "RedirectMatch ^/$ http://new.test/"} {
		out := convertApacheForTest(t, line+"\n")
		if !strings.Contains(out, "WARNING") || !strings.Contains(out, line) || strings.Contains(out, "type: redirect") {
			t.Errorf("%s not reported:\n%s", line, out)
		}
	}
	// The port 80 vhost that only sends visitors to HTTPS, in either order.
	plain := vh("80", "s.test", "Redirect permanent / https://s.test/")
	secure := vh("443", "s.test", "DocumentRoot /var/www/s\nSSLEngine on")
	for _, src := range []string{plain + secure, secure + plain} {
		out, cfg, err := apacheConvert(t, src)
		if err != nil || len(cfg.Domains) != 1 || cfg.Domains[0].Type != "static" || cfg.Domains[0].Root != "/var/www/s" || strings.Contains(out, "WARNING") {
			t.Errorf("HTTPS pair: err=%v\n%s", err, out)
		}
	}
	// That vhost alone: a redirect to itself would never end.
	for _, body := range []string{"", "DocumentRoot /var/www/s\n", "ServerAlias www.s.test\n"} {
		for _, to := range []string{"https://s.test/", "https://www.s.test/"} {
			line := "Redirect permanent / " + to
			own := to == "https://s.test/" || strings.Contains(body, "www.")
			out, cfg, err := apacheConvert(t, vh("80", "s.test", body+line))
			if err != nil || (cfg.Domains[0].Type == "redirect") == own || strings.Contains(out, "s.test: "+line) != own {
				t.Errorf("%q alone: err=%v\n%s", body+line, err, out)
			}
			if own && strings.Contains(body, "Root") && cfg.Domains[0].Root != "/var/www/s" {
				t.Errorf("site lost:\n%s", out)
			}
		}
	}
	// ProxyPass answers before Redirect.
	out, cfg, err := apacheConvert(t, vh("80", "p.test", "ProxyPass / http://127.0.0.1:9000/\nRedirect / http://else.test/"))
	if err != nil || cfg.Domains[0].Type != "proxy" || !strings.Contains(out, "p.test: Redirect / http://else.test/") {
		t.Errorf("proxy with redirect: err=%v\n%s", err, out)
	}
	// A redirect elsewhere beside a real site cannot be kept, so it is named.
	out, cfg, err = apacheConvert(t, vh("80", "s.test", "Redirect / http://else.test/")+secure)
	if err != nil || cfg.Domains[0].Type != "static" || !strings.Contains(out, "s.test: Redirect / http://else.test/") {
		t.Errorf("lost redirect: err=%v\n%s", err, out)
	}
}

func TestApachePreserveHostFallbackAndAlias(t *testing.T) {
	_, cfg, err := apacheConvert(t, `<VirtualHost *:80>
ServerName app.test
ProxyPreserveHost On
Alias /static/ /srv/app/static/
ProxyPass /static/ !
ProxyPass /api/ http://127.0.0.1:9001/
ProxyPass / http://127.0.0.1:9000/
</VirtualHost>
<VirtualHost *:80>
ServerName spa.test
DocumentRoot /srv/spa
Alias /img /srv/img
<Directory /srv/spa>
FallbackResource /index.html
</Directory>
</VirtualHost>
<VirtualHost *:80>
ServerName off.test
ProxyPass / http://127.0.0.1:9000/
</VirtualHost>
`)
	if err != nil {
		t.Fatal(err)
	}
	app, spa, off := cfg.Domains[0], cfg.Domains[1], cfg.Domains[2]
	if !app.Proxy.PreserveHost || len(app.Locations) != 2 || app.Locations[0].Root != "/srv/app/static" || !app.Locations[1].PreserveHost {
		t.Errorf("app.test: %+v %+v", app.Proxy, app.Locations)
	}
	if strings.Join(spa.TryFiles, " ") != "$uri $uri/ /index.html" || len(spa.Locations) != 1 || spa.Locations[0].Match != "/img/" {
		t.Errorf("spa.test: %v %+v", spa.TryFiles, spa.Locations)
	}
	if off.Proxy.PreserveHost {
		t.Error("control: preserve_host set without ProxyPreserveHost")
	}
	// The proxy answers before an alias it is not told to leave alone.
	out := convertApacheForTest(t, "Alias /static/ /srv/static/\nProxyPass / http://127.0.0.1:9000/\n")
	if strings.Contains(out, "root: /srv/static") || !strings.Contains(out, "Alias /static/") {
		t.Errorf("shadowed alias:\n%s", out)
	}
}
