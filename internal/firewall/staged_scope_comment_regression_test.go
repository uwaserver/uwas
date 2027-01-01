package firewall

import (
	"strings"
	"testing"
)

// allowIssued runs EnableWithRollback with staged as the `ufw show added` rule
// list and reports whether an inbound allow for port/tcp was sent to ufw.
func allowIssued(t *testing.T, staged, port string) bool {
	t.Helper()
	rs := &recordingStub{addedOut: "Added user rules (see 'ufw status' for running firewall):\n" + staged + "\n"}
	rs.install(t)
	if err := EnableWithRollback(0, []string{port}); err != nil {
		t.Fatal(err)
	}
	for _, c := range rs.got() {
		f := strings.Fields(c)
		if len(f) >= 3 && f[1] == "allow" && strings.HasPrefix(f[2], port) {
			return true
		}
	}
	return false
}

// stagedAllow reports whether staged counts as the inbound allow for port/tcp.
func stagedAllow(t *testing.T, staged, port string) bool {
	t.Helper()
	(&recordingStub{addedOut: staged + "\n"}).install(t)
	return ruleExists(GetStatus().Rules, "allow", port, "tcp", "")
}

func checkAllowControls(t *testing.T) {
	t.Helper()
	// It is sent to ufw all the same, which skips what it has in full.
	if !stagedAllow(t, "ufw allow 443/tcp", "443") || !stagedAllow(t, "ufw allow 443/tcp comment 'web'", "443") {
		t.Fatal("control: a plain staged allow must be recognized")
	}
	if !allowIssued(t, "ufw allow 22/tcp", "443") {
		t.Fatal("control: a missing allow must be added")
	}
	t.Log("CONTROL OK")
}

// F73089: stagedRules ignored the direction, interface, destination and source
// port, so a rule that opens something else counted as the inbound allow and
// EnableWithRollback switched the firewall on without it. The rule texts are
// what ufw's own get_command prints.
func TestStagedScopedRuleIsNotAPlainAllow(t *testing.T) {
	checkAllowControls(t)
	for _, staged := range []string{
		"ufw allow out 443/tcp",
		"ufw allow in on eth1 to any port 443 proto tcp",
		"ufw allow from any port 443 proto tcp",
	} {
		if !allowIssued(t, staged, "443") || stagedAllow(t, staged, "443") {
			t.Errorf("PROBLEM CONFIRMED: %q staged: EXPECTED: ufw allow 443/tcp issued before enable; ACTUAL: skipped, port 443 stays closed", staged)
		}
	}
	for _, staged := range []string{"ufw allow OpenSSH", "ufw allow 'Nginx Full'", "ufw allow to 10.0.0.5", "ufw allow out to any"} {
		(&recordingStub{addedOut: staged + "\n"}).install(t)
		if AllowsPort(GetStatus().Rules, 443, "tcp") {
			t.Errorf("PROBLEM CONFIRMED: %q staged is reported as opening port 443 to everyone", staged)
		}
	}
	(&recordingStub{addedOut: "ufw allow to any\n"}).install(t)
	if !AllowsPort(GetStatus().Rules, 443, "tcp") {
		t.Error("control: a blanket allow opens port 443")
	}
}

// F73090: the words of a rule comment were parsed as part of the rule.
func TestStagedRuleCommentIsNotParsedAsRule(t *testing.T) {
	checkAllowControls(t)
	const staged = "ufw allow 8443/tcp comment 'replaces 443/tcp for now'"
	if !allowIssued(t, staged, "443") || stagedAllow(t, staged, "443") {
		t.Errorf("PROBLEM CONFIRMED: %q staged: EXPECTED: ufw allow 443/tcp issued before enable; ACTUAL: skipped", staged)
	}
	(&recordingStub{addedOut: staged + "\nufw deny from 1.2.3.4 comment 'seen 22 times'\n"}).install(t)
	rules := GetStatus().Rules
	if len(rules) != 2 {
		t.Fatalf("rules = %+v", rules)
	}
	if r := rules[0]; r.Port != "8443" || r.Proto != "tcp" || r.From != "" || r.Comment != "replaces 443/tcp for now" {
		t.Errorf("PROBLEM CONFIRMED: rule 1 = %+v", r)
	}
	if r := rules[1]; r.Port != "" || r.From != "1.2.3.4" || r.Comment != "seen 22 times" {
		t.Errorf("PROBLEM CONFIRMED: rule 2 = %+v", r)
	}
}
