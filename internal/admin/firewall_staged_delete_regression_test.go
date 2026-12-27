package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/firewall"
)

// F73218: a rule listed while the firewall is off has number 0. The delete is
// passed on when "expect" names the rule, and only then.
func TestFirewallDeleteStagedRule(t *testing.T) {
	s := testServer()
	orig := firewallDeleteRuleExpecting
	t.Cleanup(func() { firewallDeleteRuleExpecting = orig })
	var got []firewall.Rule
	firewallDeleteRuleExpecting = func(n int, want firewall.Rule) error {
		if n != 0 {
			t.Errorf("number %d, want 0", n)
		}
		got = append(got, want)
		return nil
	}
	call := func(body string) int {
		req := httptest.NewRequest("DELETE", "/api/v1/firewall/0", strings.NewReader(body))
		req.SetPathValue("number", "0")
		rec := httptest.NewRecorder()
		s.handleFirewallDelete(rec, withAdminContext(req))
		return rec.Code
	}
	if c := call(""); c != http.StatusBadRequest || len(got) != 0 {
		t.Fatalf("CONTROL FAILED: number 0 without expect: %d", c)
	}
	t.Log("CONTROL OK")
	if c := call(`{"expect":{"number":0,"action":"ALLOW","to":"8080/tcp","port":"8080","proto":"tcp"}}`); c != http.StatusOK || len(got) != 1 || got[0].Port != "8080" {
		t.Fatalf("PROBLEM CONFIRMED\nEXPECTED: 200, rule 8080 deleted\nACTUAL: %d, %+v", c, got)
	}
}
