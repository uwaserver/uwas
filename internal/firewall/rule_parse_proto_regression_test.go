package firewall

import "testing"

// F72731 & F72733: parseUFWRule must parse port ranges/lists without /proto
// into Rule.Port, and set V6=true when (v6) is in the To column.
func TestParseUFWRulePortRangesAndToColumnV6(t *testing.T) {
	r1 := parseUFWRule("[ 1] 8000:8100                  ALLOW IN    Anywhere")
	if r1.Port != "8000:8100" || r1.V6 {
		t.Errorf("range rule = %+v, want Port=8000:8100 V6=false", r1)
	}
	if AllowsPort([]Rule{r1}, 22, "tcp") {
		t.Error("AllowsPort(22) returned true for 8000:8100 rule")
	}

	r2 := parseUFWRule("[ 2] 80,443                     ALLOW IN    Anywhere")
	if r2.Port != "80,443" {
		t.Errorf("list rule = %+v, want Port=80,443", r2)
	}

	r3 := parseUFWRule("[ 3] 443/tcp (v6)               ALLOW IN    ::/0")
	if !r3.V6 || r3.Port != "443" || r3.From != "::/0" {
		t.Errorf("v6 rule = %+v, want V6=true Port=443 From=::/0", r3)
	}
	if AllowsPort([]Rule{r3}, 443, "tcp") {
		t.Error("IPv6 ::/0 rule falsely matched IPv4 AllowsPort(443)")
	}
}
