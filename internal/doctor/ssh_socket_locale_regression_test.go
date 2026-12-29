package doctor

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The host's own socket units must not decide a test.
func init() { sshSocketPorts = func() []int { return nil } }

// F73527: with a translated ufw an inactive firewall was reported as one that
// may not allow 80 and 443, and the advice left out a port that systemd listens
// on for sshd.
func TestFirewallCheckTranslatedUFWAndSSHSocket(t *testing.T) {
	saveAndRestoreHooks(t)
	file, socket := sshdConfigFile, sshSocketPorts
	t.Cleanup(func() { sshdConfigFile, sshSocketPorts = file, socket })
	sshdConfigFile = filepath.Join(t.TempDir(), "missing")
	sshSocketPorts = func() []int { return []int{2200} }
	t.Setenv("LANG", "tr_TR.UTF-8")
	t.Setenv("LANGUAGE", "tr")
	execCommandFn = func(string, ...string) *exec.Cmd {
		return exec.Command("sh", "-c", `if [ -n "$LANGUAGE" ] || [ "$LC_ALL" != C.UTF-8 ]; then echo "Durum: etkin değil"; else echo "Status: inactive"; fi`)
	}
	c := checkFirewall()
	if c.Message != "ufw is inactive" || !strings.Contains(c.HowTo, "ufw allow 2200/tcp") {
		t.Errorf("got %q, advice %q", c.Message, c.HowTo)
	}
}
