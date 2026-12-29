//go:build unix

package phpmanager

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// F72943: Debian's /run/php/php-fpm.sock is an alternatives link to one
// branch's socket. It was accepted for every version, so a domain assigned
// 8.2 was served by the 8.3 pool. A generic socket of its own (no versioned
// name, as on RHEL) is still used.
func TestGenericFPMSocketOfAnotherBranchIsNotUsed(t *testing.T) {
	dir, err := os.MkdirTemp("", "uwas-sock") // short: unix socket path limit
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	versioned, generic := filepath.Join(dir, "php8.3-fpm.sock"), filepath.Join(dir, "php-fpm.sock")
	if err := os.WriteFile(versioned, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(versioned, generic); err != nil {
		t.Fatal(err)
	}
	origStat, origDial := osStat, netDialTimeout
	defer func() { osStat, netDialTimeout = origStat, origDial }()
	osStat = func(p string) (os.FileInfo, error) {
		if !strings.HasPrefix(p, "/run/php/") {
			return nil, os.ErrNotExist
		}
		return os.Stat(filepath.Join(dir, filepath.Base(p)))
	}
	netDialTimeout = func(string, string, time.Duration) (net.Conn, error) { return mockConn{}, nil }

	m := New(testLogger())
	m.installations = []PHPInstall{
		{Version: "8.3.6", Binary: "/usr/sbin/php-fpm8.3", SAPI: "fpm-fcgi"},
		{Version: "8.2.20", Binary: "/usr/bin/php-cgi8.2", SAPI: "cgi-fcgi"},
	}
	dp, err := m.AssignDomain("shop.test", "8.2")
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(dp.ListenAddr, "unix:") {
		t.Errorf("8.2 domain attached to %s, the 8.3 pool", dp.ListenAddr)
	}
	if got := m.detectSystemFPMSocket("8.3.6"); got != "unix:/run/php/php8.3-fpm.sock" {
		t.Errorf("8.3 socket = %q", got)
	}

	// A generic socket that is nobody else's.
	os.Remove(generic)
	if err := os.WriteFile(generic, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := m.detectSystemFPMSocket("8.2.20"); got != "unix:/run/php/php-fpm.sock" {
		t.Errorf("independent generic socket = %q, want it used", got)
	}
}
