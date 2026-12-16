package htaccess

import (
	"net"
	"testing"
)

// F7xxxx: parseIPSpec accepted an IPv4 netmask form ("10.0.0.0/255.0.0.0")
// but rejected the IPv6 one ("2001:db8::/ffff:ffff::") because it forced the
// address through To4(), which is nil for every IPv6 address. A Require ip
// line then failed closed and refused a client the netmask covers.
func TestParseIPSpecIPv6Netmask(t *testing.T) {
	cases := []struct {
		spec   string
		client string
		want   bool // client is contained in the parsed network
	}{
		{"10.0.0.0/255.0.0.0", "10.1.2.3", true},          // IPv4 netmask control
		{"10.0.0.0/255.0.0.0", "11.1.2.3", false},         // IPv4 outside
		{"2001:db8::/ffff:ffff::", "2001:db8::5", true},   // IPv6 netmask
		{"2001:db8::/ffff:ffff::", "2001:db9::5", false},  // IPv6 outside
		{"2001:db8::/32", "2001:db8::5", true},            // IPv6 CIDR control
		{"192.168.1.0/24", "192.168.1.9", true},           // IPv4 CIDR control
	}
	for _, tc := range cases {
		n, ok := parseIPSpec(tc.spec)
		if !ok {
			t.Errorf("parseIPSpec(%q) rejected a valid netmask/CIDR", tc.spec)
			continue
		}
		if got := n.Contains(net.ParseIP(tc.client)); got != tc.want {
			t.Errorf("parseIPSpec(%q).Contains(%s) = %v, want %v", tc.spec, tc.client, got, tc.want)
		}
	}
}

// The evaluated decision must agree with Apache: an IPv6 client covered by a
// netmask-based Require ip is granted, and one outside it is denied.
func TestRequireIPv6NetmaskDecision(t *testing.T) {
	rs := Convert([]Directive{{Name: "Require", Args: []string{"ip", "2001:db8::/ffff:ffff::"}}})
	if got := rs.AccessForRequest(net.ParseIP("2001:db8::5"), "GET", nil); got != AccessGranted {
		t.Errorf("covered client = %v, want AccessGranted", got)
	}
	if got := rs.AccessForRequest(net.ParseIP("2001:db9::5"), "GET", nil); got != AccessDenied {
		t.Errorf("outside client = %v, want AccessDenied", got)
	}
}
