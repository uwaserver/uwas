package server

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// autoAssignPHP registered every domain that already had a reachable FPM
// address with the first detected PHP version, whatever that address was. The
// PHP page then listed "PHP 8.6.0" next to a php8.4-fpm.sock socket.

// listenUnix starts a listener on a socket with the given file name. The
// directory is short and under /tmp because unix socket paths are limited to
// about 100 bytes, which t.TempDir() can exceed.
func listenUnix(t *testing.T, name string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "uwas-php")
	if err != nil {
		t.Skipf("cannot create a short temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, name)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	return sock
}

func registeredPHPVersions(t *testing.T, domains []config.Domain) map[string]string {
	t.Helper()
	cfg := &config.Config{
		Global:  config.GlobalConfig{LogLevel: "error", LogFormat: "text"},
		Domains: domains,
	}
	s := newMinimalServer(cfg)
	s.phpMgr = phpmanager.New(s.logger)
	// The first installation is the one used as the default.
	s.phpMgr.SetInstallationsForTesting([]phpmanager.PHPInstall{
		{Version: "8.6.0", SAPI: "fpm-fcgi"},
		{Version: "8.4.19", SAPI: "fpm-fcgi"},
	})
	s.autoAssignPHP(s.phpMgr, cfg)

	got := map[string]string{}
	for _, d := range s.phpMgr.GetDomainInstances() {
		got[d.Domain] = d.Version
	}
	return got
}

func TestAutoAssignPHPVersionFollowsSocket(t *testing.T) {
	sock84 := listenUnix(t, "php8.4-fpm.sock")
	sock86 := listenUnix(t, "php8.6-fpm.sock")
	got := registeredPHPVersions(t, []config.Domain{
		{Host: "a.local", Type: "php", PHP: config.PHPConfig{FPMAddress: "unix:" + sock84}},
		{Host: "b.local", Type: "php", PHP: config.PHPConfig{FPMAddress: sock86}},
	})
	t.Logf("EXPECTED: a.local=8.4.19 b.local=8.6.0\nACTUAL: %v", got)
	if got["a.local"] != "8.4.19" {
		t.Errorf("a.local (php8.4-fpm.sock) registered as %q, want 8.4.19", got["a.local"])
	}
	if got["b.local"] != "8.6.0" {
		t.Errorf("b.local (php8.6-fpm.sock) registered as %q, want 8.6.0", got["b.local"])
	}
}

// Control: a socket without a version in its name keeps the default.
func TestAutoAssignPHPVersionDefaultsForGenericSocket(t *testing.T) {
	sock := listenUnix(t, "php-fpm.sock")
	got := registeredPHPVersions(t, []config.Domain{
		{Host: "c.local", Type: "php", PHP: config.PHPConfig{FPMAddress: "unix:" + sock}},
	})
	if got["c.local"] != "8.6.0" {
		t.Errorf("c.local registered as %q, want the default 8.6.0", got["c.local"])
	}
}

func TestVersionForFPMAddress(t *testing.T) {
	status := []phpmanager.PHPStatus{
		{PHPInstall: phpmanager.PHPInstall{Version: "8.6.0"}},
		{PHPInstall: phpmanager.PHPInstall{Version: "8.4.19"}},
		{PHPInstall: phpmanager.PHPInstall{Version: "8.2.30"}},
	}
	const def = "8.6.0"
	cases := []struct {
		name, addr, want string
	}{
		{"unix: prefix", "unix:/run/php/php8.4-fpm.sock", "8.4.19"},
		{"bare path", "/run/php/php8.2-fpm.sock", "8.2.30"},
		{"var/run path", "/var/run/php/php8.4-fpm.sock", "8.4.19"},
		{"short socket name", "/tmp/php8.4.sock", "8.4.19"},
		{"tcp address", "127.0.0.1:9000", def},
		{"tcp address named like a version", "php8.4-fpm.sock:9000", def},
		{"generic socket name", "unix:/run/php/php-fpm.sock", def},
		{"branch not installed", "/run/php/php7.4-fpm.sock", def},
		{"8.4 does not match 8.40", "/run/php/php8.40-fpm.sock", def},
		{"empty address", "", def},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := versionForFPMAddress(tc.addr, status, def); got != tc.want {
				t.Errorf("versionForFPMAddress(%q) = %q, want %q", tc.addr, got, tc.want)
			}
		})
	}
}
