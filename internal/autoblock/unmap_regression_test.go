package autoblock

import (
	"net/netip"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// F72759: ConnOpened and ConnClosed must unmap IPv4-mapped IPv6 addresses so
// block enforcement and Unblock match IPv4 lookups.
func TestConnOpenedUnmapsIPv4MappedIPv6(t *testing.T) {
	b := New(Config{
		Enabled:        true,
		MaxConnections: 2,
		Window:         time.Minute,
		BlockDuration:  time.Minute,
	}, logger.New("error", "text"))

	mapped := netip.MustParseAddr("::ffff:203.0.113.5")
	b.ConnOpened(mapped)
	b.ConnOpened(mapped)
	b.ConnOpened(mapped) // trips

	if b.ConnOpened(mapped) {
		t.Fatal("4th ConnOpened allowed for blocked IPv4-mapped IPv6")
	}
	if !b.Blocked(mapped) || !b.BlockedAddr("203.0.113.5:1234") {
		t.Fatal("Blocked/BlockedAddr returned false for blocked IPv4-mapped IPv6")
	}
	if err := b.Unblock("203.0.113.5"); err != nil {
		t.Fatalf("Unblock(203.0.113.5) failed: %v", err)
	}
}
