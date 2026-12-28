package migrate

import (
	"reflect"
	"strings"
	"testing"
)

// F73330: nginx ends a statement at ";", not at the line end. Of several on one
// line only the first was read, so a site lost its name, root and TLS files, and
// a location its proxy_pass or "deny all".
func TestF73330NginxSeveralStatementsPerLine(t *testing.T) {
	want, err := ParseNginx(strings.NewReader(`server {
  listen 443 ssl;
  server_name a.test www.a.test;
  root /srv/a;
  ssl_certificate /c.pem;
  ssl_certificate_key /k.pem;
  location /api/ {
    proxy_read_timeout 9s;
    proxy_pass http://127.0.0.1:3000;
  }
  location /private/ {
    deny all;
  }
  location ~ "^/y\d{4}/;x$" {
    root /srv/years;
  }
  location ~ ^/z\d{2,4}$ {
    root /srv/z;
  }
  add_header X "a; root /wrong";
  index home.html;
}`))
	if err != nil || len(want) != 1 || want[0].Root != "/srv/a" || len(want[0].Locations) != 4 {
		t.Fatalf("control: %+v %v", want, err)
	}
	t.Log("CONTROL OK")
	for name, src := range map[string]string{
		"several per line": `server {
  listen 443 ssl; server_name a.test www.a.test; root /srv/a;
  ssl_certificate /c.pem; ssl_certificate_key /k.pem;
  location /api/ {
    proxy_read_timeout 9s; proxy_pass http://127.0.0.1:3000;
  }
  location /private/ { deny all; } location ~ "^/y\d{4}/;x$" { root /srv/years; }
  location ~ ^/z\d{2,4}$ { root /srv/z; }
  add_header X "a; root /wrong"; index home.html;
}`,
		"after the opening brace": `server { listen 443 ssl; server_name a.test www.a.test;
  root /srv/a; ssl_certificate /c.pem; ssl_certificate_key /k.pem;
  location /api/ { proxy_read_timeout 9s;
    proxy_pass http://127.0.0.1:3000; }
  location /private/ { deny all;
  }
  location ~ "^/y\d{4}/;x$" { root /srv/years; }
  location ~ ^/z\d{2,4}$ { root /srv/z; }
  add_header X "a; root /wrong"; index home.html; }`,
		"one line": `server { listen 443 ssl; server_name a.test www.a.test; root /srv/a; ssl_certificate /c.pem; ssl_certificate_key /k.pem; location /api/ { proxy_read_timeout 9s; proxy_pass http://127.0.0.1:3000; } location /private/ { deny all; } location ~ "^/y\d{4}/;x$" { root /srv/years; } location ~ ^/z\d{2,4}$ { root /srv/z; } add_header X "a; root /wrong"; index home.html; }`,
	} {
		got, err := ParseNginx(strings.NewReader(src))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: PROBLEM CONFIRMED\nEXPECTED: %+v\nACTUAL:   %+v (%v)", name, want, got, err)
		}
	}
}
