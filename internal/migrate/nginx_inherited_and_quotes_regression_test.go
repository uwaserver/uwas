package migrate

import (
	"strings"
	"testing"
)

// A certificate in the http block holds for every server, but one that only
// listens on plain HTTP does not use it (F73830).
func TestNginxHTTPCertificateOnlyForTLSServers(t *testing.T) {
	src := "http {\nssl_certificate /c.pem;\nssl_certificate_key /k.pem;\n" +
		"server { listen 443 ssl; server_name tls.test; root /a; }\n" +
		"server { listen 80; server_name plain.test; root /b; }\n}\n"
	c, err := ParseNginx(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	d := ConvertToUWAS(c)
	if len(d) != 2 {
		t.Fatalf("got %d domains", len(d))
	}
	if d[0].SSL.Mode != "manual" || d[0].SSL.Cert != "/c.pem" || d[0].SSL.Key != "/k.pem" {
		t.Errorf("TLS server: %+v", d[0].SSL)
	}
	if d[1].SSL.Mode != "" || d[1].SSL.Cert != "" {
		t.Errorf("plain HTTP server got TLS: %+v", d[1].SSL)
	}
}

// nginx opens a quoted argument only at the start of a word; a quote inside a
// word is data (F73831).
func TestNginxQuoteInsideWordIsData(t *testing.T) {
	src := "server {\nserver_name a.test;\nlocation /it's {\nroot /quote;\n}\nroot /srv;\nindex it's.html b.html;\n}\n"
	c, err := ParseNginx(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(c) != 1 || c[0].Root != "/srv" || len(c[0].Locations) != 1 || c[0].Locations[0].Root != "/quote" {
		t.Fatalf("parsed %+v", c)
	}
	if got := strings.Join(c[0].IndexFiles, "|"); got != "it's.html|b.html" {
		t.Errorf("index = %q", got)
	}
}

// nginx drops a backslash only before a quote or another backslash (F73831).
func TestNginxFieldsBackslash(t *testing.T) {
	for in, want := range map[string]string{
		`~^www\.(.+)$ b`: `~^www\.(.+)$|b`,
		`"a \"b\"" c`:    `a "b"|c`,
		`a\\b`:           `a\b`,
		`a\ b c`:         `a\ b|c`,
		`"" x`:           `|x`,
	} {
		if got := strings.Join(nginxFields(in), "|"); got != want {
			t.Errorf("nginxFields(%q) = %q, want %q", in, got, want)
		}
	}
}
