package migrate

import (
	"strings"
	"testing"
)

// F73340: a proxy_pass to a unix socket was carried over without a word. The
// config is valid, but UWAS dials TCP only: every request got 502.
func TestF73340NginxUnixBackendIsReported(t *testing.T) {
	warned := func(src string) bool {
		_, warnings, err := NginxToYAMLWithWarnings(strings.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(strings.Join(warnings, "\n"), "unix socket")
	}
	if warned("upstream b { server unix:/a.sock; server 127.0.0.1:3000; }\nserver { listen 80; server_name a.test; location / { proxy_pass http://b; } }") {
		t.Fatal("control: warning for a backend that is reachable")
	}
	t.Log("CONTROL OK")
	for name, src := range map[string]string{
		"direct":   "server { listen 80; server_name a.test; location / { proxy_pass http://unix:/run/app.sock:/; } }",
		"path":     "server { listen 80; server_name a.test; root /srv; location /api/ { proxy_pass http://unix:/run/app.sock; } }",
		"upstream": "upstream b { server unix:/run/app.sock fail_timeout=0; }\nserver { listen 80; server_name a.test; location / { proxy_pass http://b; } }",
	} {
		if !warned(src) {
			t.Errorf("%s: PROBLEM CONFIRMED EXPECTED: a warning about the unix socket ACTUAL: none", name)
		}
	}
}
