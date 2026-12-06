package firewall

import "testing"

func TestAllowsPort(t *testing.T) {
	rules := []Rule{
		{Action: "ALLOW", Port: "22", Proto: "tcp", From: "Anywhere"},
		{Action: "ALLOW", Port: "80", Proto: "tcp", From: "Anywhere"},
		{Action: "ALLOW", Port: "8000:8100", From: "Anywhere"},
		{Action: "ALLOW", Port: "9443", Proto: "tcp", From: "10.0.0.0/8"},
		{Action: "ALLOW", Port: "443", Proto: "tcp", From: "Anywhere (v6)", V6: true},
		{Action: "DENY", Port: "443", Proto: "tcp", From: "Anywhere"},
	}
	cases := []struct {
		port  int
		proto string
		want  bool
	}{
		{80, "tcp", true},
		{80, "udp", false},
		{8050, "tcp", true},
		{443, "tcp", false},  // only a v6 allow and a deny
		{9443, "tcp", false}, // limited source
		{22, "tcp", true},
	}
	for _, c := range cases {
		if got := AllowsPort(rules, c.port, c.proto); got != c.want {
			t.Errorf("AllowsPort(%d/%s) = %v, want %v", c.port, c.proto, got, c.want)
		}
	}
	if !AllowsPort([]Rule{{Action: "ALLOW", Port: "80,443", Proto: "tcp", From: "Anywhere"}}, 443, "tcp") {
		t.Error("comma list must cover 443")
	}
}
