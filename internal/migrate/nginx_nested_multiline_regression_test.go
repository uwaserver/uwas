package migrate

import (
	"slices"
	"strings"
	"testing"
)

func convertNginxServer(t *testing.T, body string) (NginxConfig, string, string) {
	t.Helper()
	src := "server {\n listen 80;\n server_name a.test;\n root /var/www/a;\n" + body + "}\n"
	cfgs, err := ParseNginx(strings.NewReader(src))
	if err != nil || len(cfgs) != 1 {
		t.Fatalf("parse: %v, %d servers", err, len(cfgs))
	}
	out, warnings, err := NginxToYAMLWithWarnings(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	return cfgs[0], out, strings.Join(warnings, "\n")
}

// F72889: a server closed with "deny all" was migrated as an open site without
// a warning.
func TestNginxServerDenyAllIsReported(t *testing.T) {
	for _, line := range []string{" deny all;\n", " deny \"all\";\n", " allow 192.0.2.1;\n deny all;\n"} {
		if _, _, w := convertNginxServer(t, line); !strings.Contains(w, "server deny all") {
			t.Errorf("%q: warnings = %q", line, w)
		}
	}
}

// F72890: a location nested in another was read as part of it, and its closing
// brace ended the outer location.
func TestNginxNestedLocations(t *testing.T) {
	nested := " location /uploads/ {\n location ~ \\.php$ {\n deny all;\n }\n }\n"
	_, out, w := convertNginxServer(t, nested)
	if strings.Contains(out, "- /uploads/") || !strings.Contains(w, `\.php$: deny all (inside location /uploads/)`) {
		t.Errorf("nested deny:\n%s\n%s", out, w)
	}
	if _, _, w = convertNginxServer(t, " location /uploads/ {\n location ~ \\.php$ { deny all; }\n }\n"); !strings.Contains(w, `\.php$: deny all`) {
		t.Errorf("one-line nested deny not reported: %q", w)
	}
	// What follows the nested block still belongs to the outer location.
	c, _, _ := convertNginxServer(t, " location /app/ {\n location ~ \\.php$ {\n fastcgi_pass 127.0.0.1:9000;\n }\n root /srv/app;\n }\n index x.html;\n")
	if c.Root != "/var/www/a" || len(c.IndexFiles) != 1 || len(c.Locations) != 2 || c.Locations[0].FastCGI == "" || c.Locations[1].Root != "/srv/app" {
		t.Errorf("after a nested block: %+v", c)
	}
	// A nested regex proxy holds only below the outer path: never site-wide.
	if _, out, w = convertNginxServer(t, " location /api/ {\n location ~ \\.json$ {\n proxy_pass http://127.0.0.1:9000;\n }\n }\n"); strings.Contains(out, "9000") || !strings.Contains(w, "proxy_pass http://127.0.0.1:9000 (inside location /api/)") {
		t.Errorf("nested proxy:\n%s\n%s", out, w)
	}
	// A nested prefix location names its full path and is carried over.
	if _, out, _ = convertNginxServer(t, " location / {\n location /private/ {\n deny all;\n }\n }\n"); !strings.Contains(out, "- /private/") {
		t.Errorf("nested prefix deny lost:\n%s", out)
	}
	// limit_except denies some methods, not the path.
	if _, out, w = convertNginxServer(t, " location /dav/ {\n limit_except GET {\n deny all;\n }\n root /srv;\n }\n"); strings.Contains(out, "- /dav/") || !strings.Contains(out, "/srv/dav") || !strings.Contains(w, "limit_except") {
		t.Errorf("limit_except:\n%s\n%s", out, w)
	}
	// Several blocks closed on one line, up to the server itself.
	cfgs, err := ParseNginx(strings.NewReader("server {\nserver_name a.test;\nlocation /x/ {\nlocation /x/y/ {\ndeny all; } } }\nserver {\nserver_name b.test;\n}\n"))
	if err != nil || len(cfgs) != 2 || len(cfgs[0].Locations) != 2 || !cfgs[0].Locations[0].DenyAll || cfgs[0].Locations[1].DenyAll {
		t.Errorf("shared closing line: %v %+v", err, cfgs)
	}
}

// F72891: a statement spanning lines was cut at the first line end, and a
// location with its "{" on the next line became server-level directives.
func TestNginxStatementsSpanningLines(t *testing.T) {
	c, out, _ := convertNginxServer(t, " server_name a.test # main\n   b.test\n\n   c.test;\n location /api/\n {\n proxy_pass http://127.0.0.1:9000;\n }\n location /private/\n {\n deny all;\n }\n")
	if !slices.Equal(c.ServerNames, []string{"a.test", "b.test", "c.test"}) {
		t.Errorf("server names = %q", c.ServerNames)
	}
	if !strings.Contains(out, "type: static") || !strings.Contains(out, "match: /api/") || !strings.Contains(out, "- /private/") {
		t.Errorf("brace on its own line:\n%s", out)
	}
	cfgs, err := ParseNginx(strings.NewReader("upstream app\n{\n server 127.0.0.1:81\n weight=3;\n}\nserver\n{\n server_name a.test;\n location /\n {\n proxy_pass http://app;\n }\n}\n"))
	if err != nil || len(cfgs) != 1 {
		t.Fatalf("server brace on its own line: %v, %d servers", err, len(cfgs))
	}
	if d := ConvertToUWAS(cfgs)[0]; len(d.Proxy.Upstreams) != 1 || d.Proxy.Upstreams[0].Address != "http://127.0.0.1:81" || d.Proxy.Upstreams[0].Weight != 3 {
		t.Errorf("upstream = %+v", d.Proxy)
	}
}
