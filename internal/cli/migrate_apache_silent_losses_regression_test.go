package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

func apacheSite(t *testing.T, before, addr, body string) (config.Domain, string) {
	t.Helper()
	out, cfg, err := apacheConvert(t, before+"<VirtualHost "+addr+">\nServerName a.test\nDocumentRoot /srv/a\n"+body+"\n</VirtualHost>\n")
	if err != nil || len(cfg.Domains) != 1 {
		t.Errorf("%s: %v\n%s", body, err, out)
		return config.Domain{}, out
	}
	return cfg.Domains[0], out
}

// F73680: PHP through ProxyPassMatch became a static site, which refuses .php.
func TestApacheProxyPassMatchIsPHP(t *testing.T) {
	for target, fpm := range map[string]string{
		"fcgi://127.0.0.1:9000/srv/a/$1":                   "127.0.0.1:9000",
		"unix:/run/php/fpm.sock|fcgi://localhost/srv/a/$1": "unix:/run/php/fpm.sock",
	} {
		d, out := apacheSite(t, "", "*:80", `ProxyPassMatch ^/(.*\.php(/.*)?)$ "`+target+`"`)
		if d.Type != "php" || d.PHP.FPMAddress != fpm || strings.Contains(out, "WARNING") {
			t.Errorf("%s: type %s, FPM %q\n%s", target, d.Type, d.PHP.FPMAddress, out)
		}
	}
	d, out := apacheSite(t, "", "*:80", `ProxyPassMatch ^/(img/.*)$ http://127.0.0.1:3/$1`)
	if d.Type != "static" || !strings.Contains(out, "WARNING") {
		t.Errorf("control: type %s\n%s", d.Type, out)
	}
}

// F73681: backends UWAS cannot connect to made the whole file unloadable, or
// answered 502 below their path, and nothing said so.
func TestApacheUnusableBackendsAreReported(t *testing.T) {
	for _, c := range []string{
		"ProxyPass / unix:/run/a.sock|http://localhost/",
		"ProxyPass /api unix:/run/a.sock|http://localhost/",
		"ProxyPass / ajp://127.0.0.1:8009/",
		"ProxyPass /j ajp://127.0.0.1:8009/",
		"ProxyPass / http://${BACKEND}/",
		"<Proxy balancer://c>\nBalancerMember ajp://127.0.0.1:8009\n</Proxy>\nProxyPass / balancer://c/",
	} {
		d, out := apacheSite(t, "", "*:80", c)
		if len(d.Proxy.Upstreams)+len(d.Locations) != 0 || !strings.Contains(out, "# WARNING: not migrated, behaviour differs") {
			t.Errorf("%s: want it reported and left out\n%s", c, out)
		}
	}
	d, out := apacheSite(t, "", "*:80", "ProxyPass /ws ws://127.0.0.1:3/ws\nProxyPass / http://127.0.0.1:3/")
	if len(d.Proxy.Upstreams) != 1 || len(d.Locations) != 1 || strings.Contains(out, "WARNING") {
		t.Errorf("control:\n%s", out)
	}
}

// F73682: with "AllowOverride All" the site's .htaccess rules held, access rules
// among them; the converted site ignored the files.
func TestApacheAllowOverrideKeepsHtaccess(t *testing.T) {
	dir := func(path, override string) string {
		return "<Directory " + path + ">\nAllowOverride " + override + "\n</Directory>\n"
	}
	for name, c := range map[string]struct {
		before, body string
		want         bool
	}{
		"no word":           {"", "", false},
		"none":              {"", dir("/srv/a", "None"), false},
		"all":               {"", dir(`"/srv/a/"`, "All"), true},
		"some":              {"", dir("/srv/a", "FileInfo Limit"), true},
		"parent":            {"", dir("/srv", "All"), true},
		"closest wins":      {"", dir("/srv/a", "None") + dir("/srv", "All"), false},
		"another directory": {"", dir("/srv/ab", "All") + dir("/srv/a/sub", "All"), false},
		"pattern":           {"", "<Directory ~ \"/srv/.*\">\nAllowOverride All\n</Directory>\n", false},
		"outside the vhost": {dir("/", "None") + dir("/srv/a", "All"), "", true},
	} {
		d, out := apacheSite(t, c.before, "*:80", c.body)
		if got := d.Htaccess.Mode == "import"; got != c.want {
			t.Errorf("%s: .htaccess %v, want %v\n%s", name, got, c.want, out)
		}
	}
}

// F73683: a site whose start page has another name answered 403 or 404 for "/".
func TestApacheDirectoryIndexIsKept(t *testing.T) {
	d, _ := apacheSite(t, "DirectoryIndex global.html\n", "*:80", "DirectoryIndex start.html index.html /fallback.html\n<Directory /srv/a/sub>\nDirectoryIndex sub.html\n</Directory>")
	if !slices.Equal(d.IndexFiles, []string{"start.html", "index.html"}) || d.Type != "static" {
		t.Errorf("index files %q, type %s", d.IndexFiles, d.Type)
	}
	if d, _ = apacheSite(t, "", "*:80", "DirectoryIndex app.php"); !slices.Equal(d.IndexFiles, []string{"app.php"}) || d.Type != "php" {
		t.Errorf("index files %q, type %s; want app.php, php", d.IndexFiles, d.Type)
	}
	if _, out := apacheSite(t, "", "*:80", "DirectoryIndex disabled"); strings.Contains(out, "index_files") {
		t.Errorf("control:\n%s", out)
	}
}

// F73674, F73676, F73684: client certificates, a vhost on the loopback address
// and applications Apache runs went missing without a word.
func TestApacheReportsWhatItCannotCarry(t *testing.T) {
	if _, out := apacheSite(t, "", "*:80", "SSLVerifyClient none"); strings.Contains(out, "WARNING") {
		t.Fatalf("control:\n%s", out)
	}
	for _, c := range [][2]string{
		{"*:443", "SSLVerifyClient require"},
		{"*:80", "WSGIScriptAlias / /srv/a/wsgi.py"},
		{"*:80", "JkMount /* worker1"},
		{"127.0.0.1:8080 [::1]:8080", ""},
	} {
		want := c[1]
		if want == "" {
			want = "only this machine"
		}
		if _, out := apacheSite(t, "", c[0], c[1]); !strings.Contains(out, "# WARNING") || !strings.Contains(out, want) {
			t.Errorf("%s %s: not reported\n%s", c[0], c[1], out)
		}
	}
	out, _, err := apacheConvert(t, "<VirtualHost 127.0.0.1:80>\nServerName a.test\nDocumentRoot /srv/a\n</VirtualHost>\n<VirtualHost *:443>\nServerName a.test\nDocumentRoot /srv/a\n</VirtualHost>\n")
	if err != nil || strings.Contains(out, "only this machine") {
		t.Errorf("control: a site with a public vhost too: %v\n%s", err, out)
	}
}

// F73685: members of a balancer that are switched off or stand by got their
// share of the visitors.
func TestApacheIdleBalancerMembersGetNoTraffic(t *testing.T) {
	d, out := apacheSite(t, "", "*:80", `<Proxy balancer://c>
BalancerMember http://127.0.0.1:1 loadfactor=2 status=-D
BalancerMember http://127.0.0.1:2 status=+H
BalancerMember http://127.0.0.1:3 status=D
BalancerMember http://127.0.0.1:4 status=+I
</Proxy>
ProxyPass / balancer://c/`)
	var got []string
	for _, u := range d.Proxy.Upstreams {
		got = append(got, u.Address)
	}
	if !slices.Equal(got, []string{"http://127.0.0.1:1", "http://127.0.0.1:4"}) {
		t.Errorf("upstreams %q\n%s", got, out)
	}
}
