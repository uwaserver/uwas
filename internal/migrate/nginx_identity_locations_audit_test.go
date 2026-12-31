package migrate

import (
	"strings"
	"testing"
)

func TestNginxRemainingF73910(t *testing.T) {
	control := "server { server_name s.test; location /old/ { return 301 https://old.test; } location / { return 302 https://new.test; } }"
	cfgs, err := ParseNginx(strings.NewReader(control))
	if err != nil {
		t.Fatal(err)
	}
	if d := ConvertToUWAS(cfgs)[0]; len(d.Locations) != 1 {
		t.Fatal("control", d)
	}
	src := "server { server_name s.test; location /assets/ { root /srv/static; } location / { return 302 https://new.test; } }"
	cfgs, err = ParseNginx(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	got := ConvertToUWAS(cfgs)[0].Locations
	ok := len(got) == 1 && got[0].Match == "/assets/" && got[0].Root == "/srv/static/assets"

	if !ok {
		t.Fatal("converted nginx result differs", got)
	}
}
func TestNginxRemainingF73911(t *testing.T) {
	control := "server { server_name _; root /srv/one; } server { server_name _; root /srv/two; }"
	cfgs, err := ParseNginx(strings.NewReader(control))
	if err != nil {
		t.Fatal(err)
	}
	if got := ConvertToUWAS(cfgs); len(got) != 2 {
		t.Fatal("control", got)
	}
	src := "server { server_name _; root /srv/anon; } server { server_name example.com; root /srv/real; }"
	cfgs, err = ParseNginx(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	got := ConvertToUWAS(cfgs)
	ok := len(got) == 2 && got[0].Host != got[1].Host

	if !ok {
		t.Fatal("converted nginx result differs", got)
	}
}
func TestNginxRemainingF73912(t *testing.T) {
	cfgs, err := ParseNginx(strings.NewReader("server { server_name A.test; root /srv/a; } server { server_name a.test; root /srv/a; }"))
	if err != nil {
		t.Fatal(err)
	}
	if got := ConvertToUWAS(cfgs); len(got) != 1 {
		t.Fatal("control", len(got))
	}
	cfgs, err = ParseNginx(strings.NewReader("server { server_name bücher.example; root /srv/a; } server { server_name xn--bcher-kva.example; root /srv/a; }"))
	if err != nil {
		t.Fatal(err)
	}
	got := ConvertToUWAS(cfgs)
	if len(got) != 1 {
		t.Fatal("equivalent IDN site pair not folded", len(got))
	}
}
