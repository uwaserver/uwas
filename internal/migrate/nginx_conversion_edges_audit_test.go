package migrate

import (
	"github.com/uwaserver/uwas/internal/config"
	"gopkg.in/yaml.v3"
	"strings"
	"testing"
)

func TestNginxConversionF73885(t *testing.T) {

	control := "server { server_name site.test; return 301 https://$http_host$request_uri; }"
	cfgs, err := ParseNginx(strings.NewReader(control))
	if err != nil {
		t.Fatal(err)
	}
	if d := ConvertToUWAS(cfgs)[0]; d.Redirect.Target != "https://site.test" {
		t.Fatal("control", d)
	}
	src := "server { server_name site.test; return 301 https://$http_host_extra$request_uri; }"
	cfgs, err = ParseNginx(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	got := ConvertToUWAS(cfgs)[0].Redirect.Target
	_, warnings, err := NginxToYAMLWithWarnings(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	warned := strings.Contains(strings.Join(warnings, "\n"), "$http_host_extra")
	t.Log("EXPECTED: unresolved https://$http_host_extra and warning ACTUAL:", got, warnings)
	if got != "https://$http_host_extra" || !warned {
		t.Fatal("migration did not preserve the expected configuration")
	}

}
func TestNginxConversionF73886(t *testing.T) {

	control := "server { server_name site.test; location / { return 302 https://new.test; } }"
	cfgs, err := ParseNginx(strings.NewReader(control))
	if err != nil {
		t.Fatal(err)
	}
	d := ConvertToUWAS(cfgs)[0]
	if d.Type != "redirect" || d.Redirect.Target != "https://new.test" {
		t.Fatal("control", d)
	}
	src := "server { server_name site.test; location /old/ { return 301 https://legacy.test; } location / { return 302 https://new.test; } }"
	cfgs, err = ParseNginx(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	got := ConvertToUWAS(cfgs)[0].Redirect
	t.Log("EXPECTED: main redirect302 https://new.test ACTUAL:", got.Status, got.Target)
	if got.Status != 302 || got.Target != "https://new.test" {
		t.Fatal("migration did not preserve the expected configuration")
	}

}
func TestNginxConversionF73887(t *testing.T) {
	convert := func(pass string) config.Domain {
		src := "server { server_name php.test; root /srv/php; index home.php; " + pass + " }"
		out, _, err := NginxToYAMLWithWarnings(strings.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		var cfg config.Config
		if err := yaml.Unmarshal([]byte(out), &cfg); err != nil || len(cfg.Domains) != 1 {
			t.Fatal(err, out)
		}
		return cfg.Domains[0]
	}
	control := convert("location ~ \\.php$ { fastcgi_pass 127.0.0.1:9000; }")
	if len(control.PHP.IndexFiles) != 1 || control.PHP.IndexFiles[0] != "home.php" {
		t.Fatal("control", control)
	}
	got := convert("")
	t.Log("EXPECTED: inferred PHP index home.php preserved ACTUAL:", got.Type, got.PHP.IndexFiles)
	if got.Type != "php" || len(got.PHP.IndexFiles) != 1 || got.PHP.IndexFiles[0] != "home.php" {
		t.Fatal("migration did not preserve the expected configuration")
	}

}
