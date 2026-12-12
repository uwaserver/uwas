package server

import (
	"net"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

type fakeAssignments []phpmanager.DomainPHP

func (f fakeAssignments) GetDomainInstances() []phpmanager.DomainPHP { return f }

// After a reload a PHP domain's address came from the file alone, so one
// whose address UWAS assigned at runtime answered 502 on every PHP page
// (checked on PHP 8.3: a dedicated-pool domain after POST /api/v1/reload).
func TestKeepAssignedPHPAddrs(t *testing.T) {
	const (
		defSock = "unix:/var/run/php/php-fpm.sock" // loaded default, live here
		gone    = "unix:/run/php/gone.sock"        // nothing listens
		sys     = "unix:/run/php/php8.3-fpm.sock"
	)
	mgr := fakeAssignments{
		{Domain: "own.test", ListenAddr: "127.0.0.1:9002", Dedicated: true},
		{Domain: "own-up.test", ListenAddr: "127.0.0.1:9003", Dedicated: true},
		{Domain: "shared.test", ListenAddr: sys},
		{Domain: "moved.test", ListenAddr: sys},
		{Domain: "same.test", ListenAddr: sys},
	}
	php := func(host, addr string) config.Domain {
		return config.Domain{Host: host, Type: "php", PHP: config.PHPConfig{FPMAddress: addr}}
	}
	domains := []config.Domain{
		php("own.test", gone),                   // own worker, file names a dead socket
		php("own-up.test", defSock),             // own worker, file names a live pool
		php("shared.test", gone),                // assigned the system socket at startup
		php("moved.test", "tcp:127.0.0.1:9100"), // operator points it at a live pool
		php("same.test", sys),
		php("new.test", gone), // added in the file, never assigned
		{Host: "static.test", Type: "static", PHP: config.PHPConfig{FPMAddress: gone}},
	}
	live := map[string]bool{defSock: true, "tcp:127.0.0.1:9100": true, sys: true}
	reachable := func(a string) bool { return live[a] }
	keepAssignedPHPAddrs(mgr, domains, reachable)

	want := map[string]string{
		"own.test":    "127.0.0.1:9002",
		"own-up.test": "127.0.0.1:9003", // a dedicated domain keeps its worker
		"shared.test": sys,
		"moved.test":  "tcp:127.0.0.1:9100",
		"same.test":   sys,
		"new.test":    gone,
		"static.test": gone,
	}
	for _, d := range domains {
		if got := d.PHP.FPMAddress; got != want[d.Host] {
			t.Errorf("%s: fpm_address = %q, want %q", d.Host, got, want[d.Host])
		}
	}

	keepAssignedPHPAddrs(nil, domains, reachable) // no PHP manager: no-op
}

// "tcp:host:port" is the address form the FastCGI client and the shipped
// configs use; it was dialled with its prefix and always counted as down.
func TestIsAddrReachableTCPPrefix(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for _, a := range []string{ln.Addr().String(), "tcp:" + ln.Addr().String()} {
		if !isAddrReachable(a) {
			t.Errorf("isAddrReachable(%q) = false for a listening address", a)
		}
	}
}
