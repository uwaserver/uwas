package firewall

import (
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

// #139: a rule added from the panel can carry a ufw comment.
func TestAllowPortFromCommentPassesComment(t *testing.T) {
	origLook, origCmd := execLookPathFn, execCommandFn
	defer func() { execLookPathFn, execCommandFn = origLook, origCmd }()
	execLookPathFn = func(string) (string, error) { return "/usr/sbin/ufw", nil }
	var mu sync.Mutex
	var calls [][]string
	execCommandFn = func(_ string, a ...string) *exec.Cmd {
		mu.Lock()
		calls = append(calls, a)
		mu.Unlock()
		return exec.Command("true")
	}
	if err := AllowPortFromComment("9443", "tcp", "172.17.0.0/16", "Docker -> dashboard (Uptime Kuma)"); err != nil {
		t.Fatalf("allow: %v", err)
	}
	found := false
	for _, c := range calls {
		j := strings.Join(c, " ")
		if strings.Contains(j, "allow") && strings.HasSuffix(j, "comment Docker -> dashboard (Uptime Kuma)") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no ufw allow call ending in the comment: %v", calls)
	}
}

func TestValidateRuleComment(t *testing.T) {
	for _, bad := range []string{"it's", `a"b`, "a\nb", "uwas-autoblock", strings.Repeat("x", MaxRuleCommentLen+1)} {
		if err := ValidateRuleComment(bad); err == nil || !errors.Is(err, ErrInvalidRule) {
			t.Errorf("ValidateRuleComment(%q) = %v, want an invalid-rule error", bad, err)
		}
	}
	for _, ok := range []string{"", "SSH", "UWAS dashboard (tüm 192.168 yerel ağlar)"} {
		if err := ValidateRuleComment(ok); err != nil {
			t.Errorf("ValidateRuleComment(%q) = %v", ok, err)
		}
	}
}
