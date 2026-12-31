package migrate

import (
	"strings"
	"testing"
)

func TestNginxRedirectProxyF73913(t *testing.T) {
	control := "server { server_name site.test; root /srv/site; location /api/ { proxy_pass http://127.0.0.1:8000/; } }"
	cs, err := ParseNginx(strings.NewReader(control))
	if err != nil {
		t.Fatal(err)
	}
	c := ConvertToUWAS(cs)[0]
	if c.Type != "static" || len(c.Locations) != 1 || c.Locations[0].ProxyPass != "http://127.0.0.1:8000" {
		t.Fatal("control", c)
	}
	src := "server { server_name site.test; location / { return 302 https://new.test$request_uri; } location /api/ { proxy_pass http://127.0.0.1:8000/; } }"
	cs, err = ParseNginx(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	d := ConvertToUWAS(cs)[0]
	ok := d.Type == "redirect" && d.Redirect.Target == "https://new.test" && d.Redirect.Status == 302 && d.Redirect.PreservePath && len(d.Proxy.Upstreams) == 0 && len(d.Locations) == 1 && d.Locations[0].Match == "/api/" && d.Locations[0].ProxyPass == "http://127.0.0.1:8000" && d.Locations[0].StripPrefix
	if !ok {
		t.Fatal("lost fallback or proxy exception", d.Type, d.Redirect, d.Locations)
	}
}
