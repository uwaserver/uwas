package admin

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/firewall"
)

// F73006: enabling the firewall allowed SSH on port 22 only. With sshd on
// another port no new SSH session got in, while the panel, whose confirmation
// cancels the rollback, kept working.
func TestFirewallEnableAllowsSSHDPorts(t *testing.T) {
	for _, tc := range []struct {
		name, sshd, staged string
		want, not          []string
	}{
		{"control: default port", "PermitRootLogin no\n", "", []string{"22/tcp"}, []string{"2222/tcp"}},
		{"another port", "Port 2222\nListenAddress 0.0.0.0\nListenAddress 192.0.2.1:2200\n", "", []string{"22/tcp", "2222/tcp", "2200/tcp"}, nil},
		{"a rule of the operator's stays the only one", "Port 2222\n", "ufw allow from 192.0.2.0/24 to any port 2222 proto tcp", []string{"22/tcp"}, []string{"2222/tcp"}},
		{"no sshd_config", "", "", []string{"22/tcp"}, []string{"2222/tcp"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			// Inactive ufw that records what it is asked to do.
			script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\ncase \"$*\" in\nstatus*) echo 'Status: inactive';;\n'show added') echo '" + tc.staged + "';;\nesac\n"
			if err := os.WriteFile(filepath.Join(dir, "ufw"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			origEnable, origStatus, origFile := firewallEnableWithRollback, firewallGetStatus, sshdConfigFile
			firewallEnableWithRollback = func(_ time.Duration, ports []string) error { return firewall.EnableWithRollback(0, ports) }
			firewallGetStatus = firewall.GetStatus
			sshdConfigFile = filepath.Join(dir, "sshd_config")
			t.Cleanup(func() {
				firewallEnableWithRollback, firewallGetStatus, sshdConfigFile = origEnable, origStatus, origFile
			})
			if tc.sshd != "" {
				if err := os.WriteFile(sshdConfigFile, []byte(tc.sshd), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			rec := httptest.NewRecorder()
			testServer().handleFirewallEnable(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/firewall/enable", nil)))
			data, _ := os.ReadFile(log)
			before, _, enabled := strings.Cut(string(data), "--force enable")
			if rec.Code != 200 || !enabled {
				t.Fatalf("control: HTTP %d, ufw calls:\n%s", rec.Code, data)
			}
			t.Logf("EXPECTED: allowed before enable: %v, not: %v\nACTUAL:\n%s", tc.want, tc.not, before)
			for _, p := range tc.want {
				if !strings.Contains(before, "allow "+p) {
					t.Errorf("PROBLEM CONFIRMED: %s not allowed", p)
				}
			}
			for _, p := range tc.not {
				if strings.Contains(before, "allow "+p) {
					t.Errorf("%s was opened", p)
				}
			}
			if strings.Contains(string(data), "delete") {
				t.Error("a rule was removed")
			}
		})
	}
}
