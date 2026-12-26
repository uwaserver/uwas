package fastcgi

import (
	"context"
	"net"
	"net/http"
	"net/http/fcgi"
	"testing"
)

// F72881: "tcp://host:port", the documented form of a TCP php.fpm_address, was
// dialled as host "//host" and every PHP page answered 502.
func TestAddressURLForms(t *testing.T) {
	for in, want := range map[string][2]string{
		"tcp://127.0.0.1:9000":         {"tcp", "127.0.0.1:9000"},
		"tcp:127.0.0.1:9000":           {"tcp", "127.0.0.1:9000"},
		"tcp://[::1]:9000":             {"tcp", "[::1]:9000"},
		"127.0.0.1:9000":               {"tcp", "127.0.0.1:9000"},
		"unix:///run/php/php-fpm.sock": {"unix", "/run/php/php-fpm.sock"},
		"unix:/run/php/php-fpm.sock":   {"unix", "/run/php/php-fpm.sock"},
		"/run/php/php-fpm.sock":        {"unix", "/run/php/php-fpm.sock"},
	} {
		if n, a := parseAddress(in); n != want[0] || a != want[1] {
			t.Errorf("parseAddress(%q) = %q %q, want %q", in, n, a, want)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		_ = fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	}()
	c := NewClient(PoolConfig{Address: "tcp://" + ln.Addr().String()})
	defer c.Close()
	if _, err := c.Execute(context.Background(), map[string]string{"REQUEST_METHOD": "GET", "SERVER_PROTOCOL": "HTTP/1.1"}, nil); err != nil {
		t.Errorf("request over a tcp:// address: %v", err)
	}
}
