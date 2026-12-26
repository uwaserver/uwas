package cli

import (
	"strings"
	"testing"
)

// F72811: Apache allows "ServerName [scheme://]host[:port]"; the scheme became
// part of the host, so the migrated domain never matched a request.
// F72812: a "ProxyPass /path !" exclusion was dropped without a warning and the
// path went to the backend after migration.
func TestApacheMigrationServerNameSchemeAndProxyExclusion(t *testing.T) {
	for _, name := range []string{"https://s.test:443", "https://s.test", "HTTP://s.test:8080", "s.test:443", "s.test"} {
		out, cfg, err := apacheConvert(t, "<VirtualHost *:80>\nServerName "+name+"\nDocumentRoot /var/www/s\nProxyPass /app http://127.0.0.1:3000/\n</VirtualHost>\n")
		if err != nil || len(cfg.Domains) != 1 || cfg.Domains[0].Host != "s.test" {
			t.Errorf("ServerName %s: err=%v, output:\n%s", name, err, out)
		}
		if strings.Contains(out, "# WARNING:") {
			t.Errorf("ServerName %s: unexpected warning:\n%s", name, out)
		}
	}
	out, _, err := apacheConvert(t, "<VirtualHost *:80>\nServerName s.test\nDocumentRoot /var/www/s\nProxyPass /static !\nProxyPass / http://127.0.0.1:3000/\n</VirtualHost>\n")
	if err != nil || strings.Count(out, "# WARNING:") != 1 || !strings.Contains(out, "ProxyPass /static !") {
		t.Errorf("exclusion not reported (err=%v):\n%s", err, out)
	}
	// Outside every proxied path the exclusion changes nothing.
	out, _, err = apacheConvert(t, "<VirtualHost *:80>\nServerName s.test\nDocumentRoot /var/www/s\nProxyPass /static !\nProxyPass /api http://127.0.0.1:3000/\n</VirtualHost>\n")
	if err != nil || strings.Contains(out, "# WARNING:") {
		t.Errorf("needless warning (err=%v):\n%s", err, out)
	}
}
