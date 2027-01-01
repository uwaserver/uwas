package firewall

import "testing"

// Opening the Firewall page added "deny to any" to every firewall.
func TestHealDefaultDenyLeavesOtherFirewallsAlone(t *testing.T) {
	m := &ufwModel{}
	installUFWModel(t, m)
	if err := HealDefaultDeny(); err != nil || len(m.v4)+len(m.v6) != 0 {
		t.Fatalf("firewall off: err=%v v4=%+v v6=%+v", err, m.v4, m.v6)
	}
	// "ufw allow 22", "ufw enable" in a shell.
	m.active = true
	if err := AllowPort("22", "tcp"); err != nil {
		t.Fatal(err)
	}
	if err := HealDefaultDeny(); err != nil || len(m.v4) != 1 || len(m.v6) != 1 {
		t.Fatalf("firewall without a default deny row: err=%v v4=%+v v6=%+v", err, m.v4, m.v6)
	}

	// What it is for: only the IPv6 twin is left.
	m = panelFirewall(t)
	n := len(m.v4)
	m.v4 = m.v4[:n-1]
	if err := HealDefaultDeny(); err != nil || len(m.v4) != n || !isDefaultDeny(m.v4[n-1]) {
		t.Fatalf("not healed: err=%v v4=%+v", err, m.v4)
	}

	// Turning it off leaves no default deny for later "ufw allow" to fall below.
	if err := Disable(); err != nil {
		t.Fatal(err)
	}
	for _, r := range append(append([]Rule{}, m.v4...), m.v6...) {
		if isDefaultDeny(r) {
			t.Errorf("default deny left after Disable: %+v", r)
		}
	}
	if len(m.v4) != n-1 {
		t.Errorf("other rules changed: %+v", m.v4)
	}
}
