package domain

import (
	"testing"

	"github.com/uwaserver/uwas/internal/phpmanager"
)

// #140: the FPM address chosen in Add Domain selects the engine to assign.
func TestVersionForRequestedFPM(t *testing.T) {
	st := func(ver, sapi, listen, sock string) phpmanager.PHPStatus {
		s := phpmanager.PHPStatus{ListenAddr: listen, SocketPath: sock}
		s.Version, s.SAPI = ver, sapi
		return s
	}
	status := []phpmanager.PHPStatus{
		st("8.4.27", "fpm-fcgi", "unix:/run/php/php8.4-fpm.sock", "/run/php/php8.4-fpm.sock"),
		st("8.5.12", "fpm-fcgi", "unix:/run/php/php8.5-fpm.sock", "/run/php/php8.5-fpm.sock"),
		st("8.5.12", "cgi-fcgi", "127.0.0.1:9100", ""),
	}
	cases := map[string]string{
		"unix:/run/php/php8.5-fpm.sock": "8.5.12",
		"/run/php/php8.4-fpm.sock":      "8.4.27",
		"/var/run/php/php8.5-fpm.sock":  "8.5.12", // branch from the file name
		"127.0.0.1:9100":                "8.5.12",
		"127.0.0.1:9000":                "", // template placeholder: no engine
		"/run/php/php7.4-fpm.sock":      "", // not installed
		"":                              "",
	}
	for addr, want := range cases {
		if got := versionForRequestedFPM(addr, status); got != want {
			t.Errorf("versionForRequestedFPM(%q) = %q, want %q", addr, got, want)
		}
	}
}
