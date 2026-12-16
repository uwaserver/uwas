package router

import (
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F72734: Wildcard vhost entries must not match an empty subdomain label (".example.com").
func TestWildcardDoesNotMatchEmptySubdomainLabel(t *testing.T) {
	r := NewVHostRouter([]config.Domain{
		{Host: "fallback.test", Type: "static"},
		{Host: "*.example.com", Type: "static"},
	})
	for _, h := range []string{".example.com", ".example.com:443", "example.com"} {
		if _, ok := r.LookupWithStatus(h); ok {
			t.Errorf("LookupWithStatus(%q) matched wildcard, want fallback (ok=false)", h)
		}
	}
	if d, ok := r.LookupWithStatus("sub.example.com"); !ok || d.Host != "*.example.com" {
		t.Errorf("LookupWithStatus(sub.example.com) = (%v, %v), want *.example.com", d, ok)
	}
}

// F72735: UnknownHostTracker must normalize IDN Unicode and punycode spellings
// to the same canonical key.
func TestUnknownHostTrackerNormalizesIDNPunycode(t *testing.T) {
	tr := NewUnknownHostTracker()
	tr.Block("xn--bcher-kva.example")
	if !tr.IsBlocked("bücher.example") || !tr.Record("BÜCHER.EXAMPLE.:8443") {
		t.Fatal("Unicode IDN spelling bypassed punycode block")
	}
	tr.Unblock("bücher.example")
	if tr.IsBlocked("xn--bcher-kva.example") {
		t.Fatal("Unblock by Unicode did not unblock punycode spelling")
	}
}
