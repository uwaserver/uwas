package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

func f73338Migrate(t *testing.T, src string) (*config.Config, string, error) {
	t.Helper()
	conf := filepath.Join(t.TempDir(), "site.conf")
	if err := os.WriteFile(conf, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(conf)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := convertApacheToYAML(parseApacheConfig(f))
	p := filepath.Join(filepath.Dir(conf), "uwas.yaml")
	if err := os.WriteFile(p, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	return cfg, out, err
}

// F73338: a proxied site with the usual *:80 and *:443 pair got its backend
// twice, which config validation refuses: UWAS did not load the converted file.
func TestF73338ApacheProxyInBothVHosts(t *testing.T) {
	const site = "ServerName p.test\nProxyPass /api http://127.0.0.1:4000/api\nProxyPass / http://127.0.0.1:3000/\n</VirtualHost>\n"
	for name, src := range map[string]string{
		"control: one vhost": "<VirtualHost *:80>\n" + site,
		"pair":               "<VirtualHost *:80>\n" + site + "<VirtualHost *:8443>\n" + site,
	} {
		cfg, out, err := f73338Migrate(t, src)
		if err != nil {
			t.Errorf("%s: PROBLEM CONFIRMED EXPECTED: a config that loads ACTUAL: %v\n%s", name, err, out)
			continue
		}
		if d := cfg.Domains[0]; len(cfg.Domains) != 1 || len(d.Proxy.Upstreams) != 1 || len(d.Locations) != 1 {
			t.Errorf("%s: %s", name, out)
			continue
		}
		t.Logf("CONTROL OK %s", name)
	}
}

// F73339: inside <Location /path> ProxyPass takes the path from the section. It
// was dropped, and the converted site served files instead of the application.
func TestF73339ApacheProxyPassInLocation(t *testing.T) {
	want, _, err := f73338Migrate(t, "<VirtualHost *:80>\nServerName p.test\nProxyPass /api http://127.0.0.1:4000/\nProxyPass / http://127.0.0.1:3000/\n</VirtualHost>\n")
	if err != nil || len(want.Domains[0].Locations) != 1 || want.Domains[0].Type != "proxy" {
		t.Fatalf("control: %+v %v", want, err)
	}
	t.Log("CONTROL OK")
	got, out, err := f73338Migrate(t, "<VirtualHost *:80>\nServerName p.test\n<Location \"/api\">\nProxyPass http://127.0.0.1:4000/ retry=0\n</Location>\n"+
		"<Location ~ \"/re\">\nProxyPass http://127.0.0.1:5000/\n</Location>\n<Location />\n  ProxyPass \"http://127.0.0.1:3000/\"\n</Location>\n</VirtualHost>\n")
	if err != nil {
		t.Fatalf("PROBLEM CONFIRMED EXPECTED: a config that loads ACTUAL: %v\n%s", err, out)
	}
	w, g := want.Domains[0], got.Domains[0]
	if g.Type != w.Type || len(g.Proxy.Upstreams) != 1 || g.Proxy.Upstreams[0].Address != w.Proxy.Upstreams[0].Address ||
		len(g.Locations) != 1 || g.Locations[0].Match != "/api" || g.Locations[0].ProxyPass != w.Locations[0].ProxyPass {
		t.Errorf("PROBLEM CONFIRMED EXPECTED: / and /api proxied ACTUAL:\n%s", out)
	}
	if !strings.Contains(out, `<Location ~ "/re">`) {
		t.Errorf("the regex section is not reported:\n%s", out)
	}
}
