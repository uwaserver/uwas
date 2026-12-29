package config

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadWarnings(t *testing.T, main, domain string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "domains.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"uwas.yaml": main, "domains.d/a.yaml": domain} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Load(filepath.Join(dir, "uwas.yaml"))
	if err != nil {
		t.Fatalf("%s\n%s: %v", main, domain, err)
	}
	return strings.Join(cfg.Warnings, "\n")
}

const (
	quietMain = "global:\n  log_level: info\n"
	quietSite = "host: a.test\ntype: static\nroot: /srv/a\nssl:\n  mode: \"off\"\n"
)

// F73717: what follows a second "---" is not read; a site there was missing
// without a word.
func TestLoadReportsASecondYAMLDocument(t *testing.T) {
	second := "---\n" + strings.ReplaceAll(quietSite, "a.test", "b.test")
	for _, c := range [][2]string{{quietMain, quietSite + second}, {quietMain + "---\nglobal:\n  log_level: debug\n", quietSite}} {
		if w := loadWarnings(t, c[0], c[1]); !strings.Contains(w, "is ignored") {
			t.Errorf("%q: warnings %q", c, w)
		}
	}
	for _, site := range []string{quietSite, "---\n" + quietSite, "---\n" + quietSite + "...\n", quietSite + "---\n", quietSite + "---\n# end\n"} {
		if w := loadWarnings(t, quietMain, site); w != "" {
			t.Errorf("control %q: %q", site, w)
		}
	}
}

// F73718: a misspelt domains_dir or include took every site with it, silently.
func TestLoadReportsAMissingDomainSource(t *testing.T) {
	for _, extra := range []string{"domains_dir: domain.d\n", "include:\n  - sites/extra.yaml\n"} {
		if w := loadWarnings(t, quietMain+extra, quietSite); !strings.Contains(w, "does not exist") {
			t.Errorf("%q: %q", extra, w)
		}
	}
	fresh := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(fresh, []byte(quietMain+"domains_dir: domains.d\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(fresh); err != nil || len(cfg.Warnings) != 0 {
		t.Errorf("control: a new installation without a domain yet: %v, %v", cfg, err)
	}
	for _, extra := range []string{"", "domains_dir: domains.d\n", "include:\n  - sites/*.yaml\n"} {
		if w := loadWarnings(t, quietMain+extra, quietSite); w != "" {
			t.Errorf("control %q: %q", extra, w)
		}
	}
}

// F73719: a location proxy_pass UWAS cannot connect to was accepted without a
// word, and every request below the path failed.
func TestLoadReportsAnUnusableLocationProxy(t *testing.T) {
	loc := func(target string) string {
		return quietSite + "locations:\n  - match: /x\n    proxy_pass: \"" + target + "\"\n"
	}
	for _, target := range []string{"ftp://127.0.0.1/", "http://", "http://169.254.169.254/"} {
		if IsPrivateProxyUpstreamSafe(target) == nil {
			req, err := http.NewRequest("GET", target, nil)
			if err == nil {
				_, err = http.DefaultTransport.RoundTrip(req)
			}
			if err == nil {
				t.Errorf("control: %s can be proxied to", target)
			}
		}
		if w := loadWarnings(t, quietMain, loc(target)); !strings.Contains(w, "a.test: location /x proxy_pass") {
			t.Errorf("%s: %q", target, w)
		}
	}
	for _, target := range []string{"127.0.0.1:4000", "http://127.0.0.1:4000/v1", "wss://a.example/ws", "apps://shop"} {
		if w := loadWarnings(t, quietMain, loc(target)); w != "" {
			t.Errorf("control %s: %q", target, w)
		}
	}
}
