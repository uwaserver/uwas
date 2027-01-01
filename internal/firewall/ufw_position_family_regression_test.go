package firewall

import (
	"fmt"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// ufwModel is a ufw that keeps IPv4 and IPv6 rules in two lists, as the real
// one does (ufw 0.36.2 frontend.set_rule): `ufw status numbered` lists IPv4
// first, and a rule whose source is an IPv6 address cannot be inserted at a
// number that belongs to an IPv4 rule ("Invalid position").
type ufwModel struct {
	active bool
	v4, v6 []Rule
}

func installUFWModel(t *testing.T, m *ufwModel) {
	t.Helper()
	oc, ol, og := execCommandFn, execLookPathFn, runtimeGOOS
	t.Cleanup(func() { execCommandFn, execLookPathFn, runtimeGOOS = oc, ol, og })
	runtimeGOOS = "linux"
	execLookPathFn = fakeLookPath(true)
	execCommandFn = func(_ string, a ...string) *exec.Cmd {
		out, code := m.run(a)
		return fakeOutputCmd(out, code)
	}
}

func (m *ufwModel) run(a []string) (string, int) {
	switch {
	case a[0] == "status":
		if !m.active {
			return "Status: inactive\n", 0
		}
		out := "Status: active\n\n"
		for i, r := range append(append([]Rule{}, m.v4...), m.v6...) {
			to, from := "Anywhere", r.From
			if r.Port != "" {
				to = r.Port
				if r.Proto != "" {
					to += "/" + r.Proto
				}
			}
			if r.V6 {
				to += " (v6)"
			}
			if from == "" {
				from = "Anywhere"
				if r.V6 {
					from += " (v6)"
				}
			}
			out += fmt.Sprintf("[%2d] %-26s %-11s %s", i+1, to, r.Action+" IN", from)
			if r.Comment != "" {
				out += " # " + r.Comment
			}
			out += "\n"
		}
		return out, 0
	case a[0] == "--force" && a[1] == "enable":
		m.active = true
		return "", 0
	case a[0] == "disable":
		m.active = false
		return "", 0
	case a[0] == "show":
		out := "Added user rules (see 'ufw status' for running firewall):\n"
		for _, r := range append(append([]Rule{}, m.v4...), m.v6...) {
			if r.V6 && r.From == "" {
				continue // the twin of an IPv4 rule is printed once
			}
			args, _ := buildPortRuleArgs(r.Action, r.Port, r.Proto, r.From, 0)
			out += "ufw " + strings.TrimSuffix(strings.Replace(strings.Join(args, " "), "from any to any", "to any", 1), " ")
			if r.Comment != "" {
				out += " comment '" + r.Comment + "'"
			}
			out += "\n"
		}
		return out, 0
	case a[0] == "--force" && a[1] == "delete":
		if n, err := strconv.Atoi(a[2]); err == nil {
			if n <= len(m.v4) {
				m.v4 = append(m.v4[:n-1:n-1], m.v4[n:]...)
			} else if n -= len(m.v4); n >= 1 && n <= len(m.v6) {
				m.v6 = append(m.v6[:n-1:n-1], m.v6[n:]...)
			} else {
				return "ERROR: Could not find rule", 1
			}
			return "", 0
		}
		return m.set(a[2:], 0, true)
	case a[0] == "insert":
		n, _ := strconv.Atoi(a[1])
		return m.set(a[2:], n, false)
	case a[0] == "prepend":
		return m.set(a[1:], -1, false)
	case a[0] == "allow" || a[0] == "deny" || a[0] == "reject":
		return m.set(a, 0, false)
	}
	return "", 0
}

// set adds (pos 0), prepends (-1), inserts or removes a rule.
func (m *ufwModel) set(a []string, pos int, remove bool) (string, int) {
	r := Rule{Action: strings.ToUpper(a[0])}
	for i := 1; i < len(a); i++ {
		switch a[i] {
		case "from":
			if i++; a[i] != "any" {
				r.From = a[i]
			}
		case "to":
			i++
		case "port":
			i++
			r.Port = a[i]
		case "proto":
			i++
			r.Proto = a[i]
		case "comment":
			i++
			r.Comment = a[i]
		default:
			r.Port, r.Proto, _ = strings.Cut(a[i], "/")
		}
	}
	if strings.Contains(r.Port, ":") && r.Proto == "" {
		return "ERROR: Must specify 'tcp' or 'udp' with multiple ports", 1
	}
	fam := "both"
	if r.From != "" {
		fam = "v4"
		if strings.Contains(r.From, ":") {
			fam = "v6"
		}
	}
	if pos > len(m.v4)+len(m.v6) || fam == "v6" && pos > 0 && pos <= len(m.v4) || fam == "v4" && pos > len(m.v4) {
		return fmt.Sprintf("ERROR: Invalid position '%d'", pos), 1
	}
	put := func(list []Rule, p int, v6 bool) []Rule {
		x := r
		x.V6 = v6
		out := []Rule{}
		for _, have := range list {
			if have.Action == x.Action && have.Port == x.Port && have.Proto == x.Proto && have.From == x.From {
				if remove {
					continue
				}
				return list // "Skipping adding existing rule"
			}
			out = append(out, have)
		}
		if remove {
			return out
		}
		if p < 0 {
			p = 1
		}
		if p == 0 || p > len(out) {
			return append(out, x)
		}
		return append(out[:p-1:p-1], append([]Rule{x}, out[p-1:]...)...)
	}
	n4 := len(m.v4)
	if fam != "v6" {
		m.v4 = put(m.v4, pos, false)
	}
	if fam != "v4" {
		p := pos
		if p > n4 {
			p -= n4
		} else if p > 0 { // an IPv4 position: next to the same rule's twin
			p = 0
			if pos < len(m.v4) {
				next := m.v4[pos]
				for i, x := range m.v6 {
					if x.Action == next.Action && x.Port == next.Port && x.Proto == next.Proto && x.From == next.From {
						p = i + 1
					}
				}
			}
		}
		m.v6 = put(m.v6, p, true)
	}
	return "", 0
}

// verdict is what the kernel does with a new connection: the first match.
func (m *ufwModel) verdict(src, port string) string {
	ip := netip.MustParseAddr(src)
	list := m.v4
	if ip.Is6() {
		list = m.v6
	}
	for _, r := range list {
		if r.From != "" {
			p, err := netip.ParsePrefix(r.From)
			if err != nil {
				p = netip.PrefixFrom(netip.MustParseAddr(r.From), ip.BitLen())
			}
			if !p.Contains(ip) {
				continue
			}
		}
		if r.Port != "" {
			lo, hi, _ := parsePortSpec(r.Port)
			if n, _ := strconv.Atoi(port); n < lo || n > hi {
				continue
			}
		}
		return r.Action
	}
	return "DENY" // default policy
}

// panelFirewall is what "Enable firewall" in the panel leaves behind.
func panelFirewall(t *testing.T) *ufwModel {
	t.Helper()
	m := &ufwModel{active: true}
	installUFWModel(t, m)
	for _, p := range []string{"22", "80", "443"} {
		if err := AllowPort(p, "tcp"); err != nil {
			t.Fatal(err)
		}
	}
	if err := EnsureDefaultDenyAtBottom(); err != nil {
		t.Fatal(err)
	}
	return m
}

func expect(t *testing.T, what, want, got string) {
	t.Helper()
	if got != want {
		t.Errorf("PROBLEM CONFIRMED %s\nEXPECTED: %s\nACTUAL:   %s", what, want, got)
		return
	}
	t.Logf("PROBLEM NOT REPRODUCED %s: %s", what, got)
}

func control(t *testing.T, ok bool, what string) {
	t.Helper()
	if !ok {
		t.Fatalf("CONTROL FAILED: %s", what)
	}
	t.Log("CONTROL OK")
}

// F73210: `ufw insert 1 deny from <IPv6>` is refused while any IPv4 rule
// exists, so no IPv6 address was ever blocked, by hand or automatically.
func TestBlockIPWorksForIPv6(t *testing.T) {
	m := panelFirewall(t)
	control(t, BlockIP("203.0.113.9", "") == nil && m.verdict("203.0.113.9", "443") == "DENY", "IPv4 block")
	err := BlockIP("2001:db8::9", "")
	expect(t, "block an IPv6 address", "err=<nil> verdict=DENY", fmt.Sprintf("err=%v verdict=%s", err, m.verdict("2001:db8::9", "443")))
	if got := m.verdict("2001:db8::10", "443"); got != "ALLOW" {
		t.Errorf("other IPv6 visitors: %s", got)
	}
	if err := BlockIP("2001:db8::10", ""); err != nil || m.verdict("2001:db8::10", "80") != "DENY" {
		t.Errorf("second IPv6 block: err=%v", err)
	}
	if err := UnblockIP("2001:db8::9"); err != nil || m.verdict("2001:db8::9", "443") != "ALLOW" {
		t.Errorf("unblock: err=%v verdict=%s", err, m.verdict("2001:db8::9", "443"))
	}
}

// F73211: an allow is inserted above the default deny, whose IPv4 number ufw
// refuses for an IPv6 source.
func TestAllowFromIPv6Source(t *testing.T) {
	m := panelFirewall(t)
	control(t, AllowPortFrom("3306", "tcp", "203.0.113.7") == nil && m.verdict("203.0.113.7", "3306") == "ALLOW", "IPv4 source")
	err := AllowPortFrom("3306", "tcp", "2001:db8:1::/48")
	expect(t, "allow an IPv6 source", "err=<nil> verdict=ALLOW", fmt.Sprintf("err=%v verdict=%s", err, m.verdict("2001:db8:1::5", "3306")))
	if got := m.verdict("2001:db8:2::5", "3306"); got != "DENY" {
		t.Errorf("other IPv6 sources: %s", got)
	}
	// Without an IPv6 rule there is no IPv6 position: append.
	m.v6 = nil
	if err := AllowPortFrom("5432", "tcp", "2001:db8::1"); err != nil || m.verdict("2001:db8::1", "5432") != "ALLOW" {
		t.Errorf("no IPv6 rules yet: err=%v", err)
	}
}

// F73212: a deny for one source was appended below the allows for everyone, so
// the panel said "Rule added" and the address kept its access.
func TestDenyFromSourceTakesEffect(t *testing.T) {
	m := panelFirewall(t)
	control(t, m.verdict("198.51.100.4", "443") == "ALLOW" && m.verdict("198.51.100.4", "8080") == "DENY", "before")
	if err := DenyPortFrom("", "", "198.51.100.4"); err != nil {
		t.Fatal(err)
	}
	expect(t, "deny one address on every port", "DENY", m.verdict("198.51.100.4", "443"))
	if err := DenyPortFrom("22", "tcp", "198.51.100.0/24"); err != nil {
		t.Fatal(err)
	}
	expect(t, "deny a network on port 22", "DENY", m.verdict("198.51.100.77", "22"))
	if got := m.verdict("198.51.100.77", "443"); got != "ALLOW" {
		t.Errorf("port 443 for that network: %s", got)
	}
	if err := DenyPortFrom("80", "tcp", "2001:db8::/32"); err != nil {
		t.Fatal(err)
	}
	expect(t, "deny an IPv6 network on port 80", "DENY", m.verdict("2001:db8::5", "80"))
	if m.verdict("203.0.113.1", "22") != "ALLOW" || m.verdict("2a00::1", "80") != "ALLOW" {
		t.Error("everyone else lost access")
	}
}

// A narrower allow at the top stays an exception to a wider deny added later, an allow for
// everyone does not undo an earlier deny, and "every address" stays at the
// bottom where it cannot lock the server.
func TestDenyFromSourceKeepsExceptions(t *testing.T) {
	m := panelFirewall(t)
	m.v4 = append([]Rule{{Action: "ALLOW", Port: "22", Proto: "tcp", From: "203.0.113.10"}}, m.v4...)
	for _, err := range []error{
		DenyPortFrom("", "", "203.0.113.0/24"),
		DenyPortFrom("8080", "tcp", "192.0.2.1"),
		AllowPort("8080", "tcp"),
		DenyPortFrom("", "", "0.0.0.0/0"),
		AllowPortFrom("443", "tcp", "203.0.113.20"), // an exception added later
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range [][3]string{
		{"203.0.113.10", "22", "ALLOW"}, {"203.0.113.11", "22", "DENY"},
		{"203.0.113.20", "443", "ALLOW"}, {"203.0.113.20", "80", "DENY"},
		{"192.0.2.1", "8080", "DENY"}, {"192.0.2.2", "8080", "ALLOW"}, {"192.0.2.2", "443", "ALLOW"},
	} {
		if got := m.verdict(c[0], c[1]); got != c[2] {
			t.Errorf("%s port %s: %s, want %s\n%+v", c[0], c[1], got, c[2], m.v4)
		}
	}
}

// F73213: the panel offers "both" for the protocol; ufw refuses a port range
// without one, and the reason was replaced by "firewall rule failed".
func TestPortRangeForBothProtocols(t *testing.T) {
	m := panelFirewall(t)
	control(t, AllowPort("8000:8100", "tcp") == nil && AllowPort("9000", "") == nil, "range with protocol, port without")
	err := AllowPortFromComment("6000:6100", "", "", "voice")
	n := 0
	for _, r := range GetStatus().Rules {
		if r.Port == "6000:6100" && !r.V6 && r.Comment == "voice" {
			n++
		}
	}
	expect(t, "allow a range for both protocols", "err=<nil> rules=2", fmt.Sprintf("err=%v rules=%d", err, n))
	if m.verdict("192.0.2.2", "6050") != "ALLOW" {
		t.Error("range not reachable")
	}
	execCommandFn = func(_ string, a ...string) *exec.Cmd {
		if a[0] == "status" {
			return fakeOutputCmd("Status: active\n", 0)
		}
		return fakeOutputCmd("ERROR: Could not load logging rules\n", 1)
	}
	if err := AllowPort("7000", "tcp"); err == nil || !strings.Contains(err.Error(), "Could not load logging rules") {
		t.Errorf("ufw's reason is missing: %v", err)
	}
}

// F73218: rules prepared while the firewall is off have no number, and the
// panel's Delete was refused for them ("invalid rule number").
func TestDeleteStagedRule(t *testing.T) {
	m := &ufwModel{}
	installUFWModel(t, m)
	for _, err := range []error{AllowPort("22", "tcp"), AllowPortFromComment("8080", "tcp", "", "old app"), DenyPortFrom("", "", "192.0.2.1")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	st := GetStatus()
	old := Rule{}
	for _, r := range st.Rules {
		if r.Port == "8080" {
			old = r
		}
	}
	control(t, st.Staged && len(st.Rules) == 3 && old.Port == "8080" && old.Number == 0, "staged rules listed")
	err := DeleteRuleExpecting(0, old)
	left := GetStatus().Rules
	expect(t, "delete a staged rule", "err=<nil> left=2", fmt.Sprintf("err=%v left=%d", err, len(left)))
	for _, r := range left {
		if r.Port == "8080" {
			t.Error("the selected rule is still there")
		}
	}
	if err := DeleteRuleExpecting(0, old); err == nil {
		t.Error("deleting it again reported success")
	}
	m.active = true
	if err := DeleteRuleExpecting(0, st.Rules[0]); err == nil {
		t.Error("an active firewall has numbers; 0 must be refused")
	}
}

// F73219: opening the Firewall page puts the default deny into the list while
// the firewall is still off; the allows added afterwards, SSH among them, went
// below it and "Enable" cut the server off until the rollback.
func TestEnableAfterStagedDefaultDenyKeepsAccess(t *testing.T) {
	m := &ufwModel{}
	installUFWModel(t, m)
	if err := EnableWithRollback(0, []string{"22", "80"}); err != nil {
		t.Fatal(err)
	}
	control(t, m.verdict("192.0.2.2", "22") == "ALLOW", "enable without visiting the page first")

	m = &ufwModel{}
	installUFWModel(t, m)
	if err := EnsureDefaultDenyAtBottom(); err != nil { // GET /api/v1/firewall
		t.Fatal(err)
	}
	for _, err := range []error{
		AllowPort("8080", "tcp"),
		AllowPortFrom("3306", "tcp", "2001:db8::1"),
		DenyPortFrom("", "", "198.51.100.4"),
		DenyPortFrom("", "", "2001:db8::bad"),
		EnableWithRollback(0, []string{"22", "80"}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	expect(t, "SSH after enabling", "v4=ALLOW v6=ALLOW", "v4="+m.verdict("192.0.2.2", "22")+" v6="+m.verdict("2a00::1", "22"))
	for _, c := range [][3]string{
		{"192.0.2.2", "80", "ALLOW"}, {"192.0.2.2", "8080", "ALLOW"}, {"2001:db8::1", "3306", "ALLOW"},
		{"198.51.100.4", "80", "DENY"}, {"2001:db8::bad", "80", "DENY"}, {"192.0.2.2", "9999", "DENY"},
	} {
		if got := m.verdict(c[0], c[1]); got != c[2] {
			t.Errorf("%s port %s: %s, want %s", c[0], c[1], got, c[2])
		}
	}
}
