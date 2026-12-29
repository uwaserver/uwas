package admin

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/uwaserver/uwas/internal/firewall"
)

// The other tests must not depend on whether this host has an ssh.socket.
func init() { sshSocketPorts = func() []int { return nil } }

// F73593: with a socket-activated sshd on another port, enabling the firewall
// did not open that port, and a new SFTP account was shown port 22.
func TestSSHSocketPortsAreAllowedAndShown(t *testing.T) {
	origFile, origPorts := sshdConfigFile, sshSocketPorts
	t.Cleanup(func() { sshdConfigFile, sshSocketPorts = origFile, origPorts })
	sshdConfigFile = filepath.Join(t.TempDir(), "sshd_config")
	if err := os.WriteFile(sshdConfigFile, []byte("Port 2200\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		socket  []int
		rules   []firewall.Rule
		allowed []string
		shown   string
	}{
		{nil, nil, []string{"2200"}, "2200"},
		// sshd_config stays covered: it applies once the unit is regenerated.
		{[]int{2222}, nil, []string{"2200", "2222"}, "2222"},
		{[]int{22}, nil, []string{"2200"}, "22"},
		{[]int{2222}, []firewall.Rule{{Action: "ALLOW", Port: "2222", From: "192.0.2.0/24"}}, []string{"2200"}, "2222"},
	} {
		sshSocketPorts = func() []int { return tc.socket }
		if got := extraSSHPorts(tc.rules); !slices.Equal(got, tc.allowed) {
			t.Errorf("PROBLEM CONFIRMED: socket %v: allowed %v, want %v", tc.socket, got, tc.allowed)
		}
		if got := sftpPort(); got != tc.shown {
			t.Errorf("PROBLEM CONFIRMED: socket %v: port shown %s, want %s", tc.socket, got, tc.shown)
		}
	}
}
