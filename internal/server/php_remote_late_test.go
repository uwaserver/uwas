package server

import (
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// After a reboot the PHP container of a site can come up later than UWAS. The
// site was moved to this server's own PHP and stayed there.
func TestLatePHPOnAnotherHostKeepsItsSite(t *testing.T) {
	const remote = "tcp://192.0.2.1:9000" // TEST-NET: nothing answers
	cfg := &config.Config{
		Global: config.GlobalConfig{LogLevel: "error", LogFormat: "text"},
		Domains: []config.Domain{
			{Host: "remote.local", Type: "php", Root: t.TempDir(), PHP: config.PHPConfig{FPMAddress: remote}},
			{Host: "gone.local", Type: "php", Root: t.TempDir(), PHP: config.PHPConfig{FPMAddress: "127.0.0.1:1"}},
			{Host: "name.local", Type: "php", Root: t.TempDir(), PHP: config.PHPConfig{FPMAddress: "php-container.invalid:9000"}},
		},
	}
	s := newMinimalServer(cfg)
	s.phpMgr = phpmanager.New(s.logger)
	t.Cleanup(s.phpMgr.StopAll)
	s.phpMgr.SetInstallationsForTesting([]phpmanager.PHPInstall{{Version: "8.4.19", Binary: "/nonexistent/php-cgi8.4", SAPI: "cgi-fcgi"}})
	s.autoAssignPHP(s.phpMgr, cfg)

	got := map[string]string{}
	for _, d := range s.phpMgr.GetDomainInstances() {
		got[d.Domain] = d.ListenAddr
	}
	if got["remote.local"] != remote {
		t.Errorf("site with PHP on another host moved to %q", got["remote.local"])
	}
	if got["name.local"] == "php-container.invalid:9000" || got["name.local"] == "" {
		t.Errorf("control: a name that does not resolve must be replaced, got %q", got["name.local"])
	}
	if got["gone.local"] == "127.0.0.1:1" || got["gone.local"] == "" {
		t.Errorf("control: a dead local address must be replaced, got %q", got["gone.local"])
	}
}

func TestIsOtherHostAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"": false, "unix:/run/php/php8.4-fpm.sock": false, "/run/php.sock": false, "127.0.0.1:9001": false,
		"tcp://127.0.0.1:9000": false, "tcp:localhost:9000": false, "[::1]:9000": false, "0.0.0.0:9000": false, "9000": false,
		"php-container.invalid:9000": false, "tcp://10.0.0.5:9000": true, "172.17.0.2:9000": true, "[2001:db8::1]:9000": true,
	} {
		if got := isOtherHostAddr(addr); got != want {
			t.Errorf("%q: %v, want %v", addr, got, want)
		}
	}
}
