package migrate

import (
	"strings"
	"testing"
)

// F72831: a fastcgi_pass naming an "upstream" block was written out as the
// group's name, an address PHP is never reached on.
func TestNginxFastCGIPassResolvesUpstreamGroup(t *testing.T) {
	for name, tc := range map[string]struct{ group, pass, want string }{
		"unix socket":   {"server unix:/run/php/php8.3-fpm.sock;", "php-handler", "unix:/run/php/php8.3-fpm.sock"},
		"tcp":           {"server 127.0.0.1:9000;", "php-handler", "127.0.0.1:9000"},
		"skips down":    {"server 127.0.0.1:9000 down; server 127.0.0.1:9001 backup; server unix:/run/b.sock weight=2;", "php-handler", "unix:/run/b.sock"},
		"no usable one": {"server 127.0.0.1:9000 down;", "php-handler", "php-handler"},
		"direct":        {"server 127.0.0.1:9000;", "unix:/run/php/x.sock", "unix:/run/php/x.sock"},
		"other name":    {"server 127.0.0.1:9000;", "php:9000", "php:9000"},
	} {
		cfgs, err := ParseNginx(strings.NewReader("upstream php-handler { " + tc.group + " }\nserver {\n server_name p.test;\n root /srv/p;\n location ~ \\.php$ {\n  fastcgi_pass " + tc.pass + ";\n }\n}\n"))
		if err != nil {
			t.Fatal(err)
		}
		if d := ConvertToUWAS(cfgs)[0]; d.Type != "php" || d.PHP.FPMAddress != tc.want {
			t.Errorf("%s: type %s, fpm_address %q, want %q", name, d.Type, d.PHP.FPMAddress, tc.want)
		}
	}
}
