package server

import (
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

func configuredPHPVersions(t *testing.T, installs []phpmanager.PHPInstall, domains []config.Domain) map[string]string {
	t.Helper()
	cfg := &config.Config{Global: config.GlobalConfig{LogLevel: "error", LogFormat: "text"}, Domains: domains}
	s := newMinimalServer(cfg)
	s.phpMgr = phpmanager.New(s.logger)
	t.Cleanup(s.phpMgr.StopAll)
	s.phpMgr.SetInstallationsForTesting(installs)
	s.autoAssignPHP(s.phpMgr, cfg)
	got := map[string]string{}
	for _, d := range s.phpMgr.GetDomainInstances() {
		got[d.Domain] = d.Version
	}
	return got
}

// F72101: a domain on a worker UWAS starts (a dedicated pool, or php-cgi on
// a port) came back on the first detected PHP version after a restart, not
// on the one the operator had moved it to: the port says nothing about the
// version and php.version did not exist.
func TestAutoAssignPHPKeepsConfiguredVersion(t *testing.T) {
	installs := []phpmanager.PHPInstall{
		{Version: "8.6.0", Binary: "/nonexistent/php-cgi8.6", SAPI: "cgi-fcgi"},
		{Version: "8.4.19", Binary: "/nonexistent/php-cgi8.4", SAPI: "cgi-fcgi"},
	}
	got := configuredPHPVersions(t, installs, []config.Domain{
		{Host: "dedicated.example", Type: "php", Root: t.TempDir(),
			PHP: config.PHPConfig{Pool: config.PHPPoolDedicated, FPMAddress: "127.0.0.1:1", Version: "8.4.19"}},
		{Host: "cgi.example", Type: "php", Root: t.TempDir(), PHP: config.PHPConfig{Version: "8.4"}},
		{Host: "plain.example", Type: "php", Root: t.TempDir()},
	})
	if got["dedicated.example"] != "8.4.19" || got["cgi.example"] != "8.4.19" || got["plain.example"] != "8.6.0" {
		t.Fatalf("versions %v, want dedicated/cgi on 8.4.19 and plain on the default 8.6.0", got)
	}
}
