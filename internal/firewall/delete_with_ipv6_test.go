package firewall

import (
	"errors"
	"testing"
)

func TestDeleteRuleWithIPv6(t *testing.T) {
	m := panelFirewall(t)
	rules := GetStatus().Rules
	var https Rule
	for _, r := range rules {
		if r.Port == "443" && !r.V6 {
			https = r
		}
	}
	if err := DeleteRuleWithIPv6(https.Number+1, https); !errors.Is(err, ErrRuleChanged) {
		t.Errorf("another rule at that number: %v", err)
	}
	if err := DeleteRuleWithIPv6(https.Number, https); err != nil {
		t.Fatal(err)
	}
	if v4, v6 := m.verdict("192.0.2.2", "443"), m.verdict("2a00::1", "443"); v4 != "DENY" || v6 != "DENY" {
		t.Errorf("443 after delete: v4=%s v6=%s", v4, v6)
	}
	for _, port := range []string{"22", "80"} {
		if v4, v6 := m.verdict("192.0.2.2", port), m.verdict("2a00::1", port); v4 != "ALLOW" || v6 != "ALLOW" {
			t.Errorf("%s: v4=%s v6=%s", port, v4, v6)
		}
	}
}

// With the firewall off, a rule that is left for IPv6 alone looks complete.
func TestEnableAddsMissingIPv4HalfOfStagedRule(t *testing.T) {
	m := panelFirewall(t)
	var ssh Rule
	for _, r := range GetStatus().Rules {
		if r.Port == "22" && !r.V6 {
			ssh = r
		}
	}
	if err := DeleteRuleExpecting(ssh.Number, ssh); err != nil {
		t.Fatal(err)
	}
	if err := Disable(); err != nil {
		t.Fatal(err)
	}
	if err := EnableWithRollback(0, []string{"22", "80"}); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"192.0.2.2", "2a00::1"} {
		for _, port := range []string{"22", "80"} {
			if got := m.verdict(src, port); got != "ALLOW" {
				t.Errorf("%s port %s: %s", src, port, got)
			}
		}
	}
}
