package doctor

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// F73266: PHP 8.6, which UWAS installs, was unknown to Doctor: with a running
// php8.6-fpm it reported "No PHP-FPM or PHP-CGI found".
func TestPHPFPMOfNewestBranchIsFound(t *testing.T) {
	saveAndRestoreHooks(t)
	netDialTimeoutFn = func(string, string, time.Duration) (net.Conn, error) { return fakeConn{}, nil }
	execLookPathFn = fakeLookPath(map[string]bool{})
	execCommandFn = fakeCmd("")
	for _, v := range []string{"8.5", "8.6"} {
		osStatFn = fakeStat(map[string]bool{"/run/php/php" + v + "-fpm.sock": true})
		if c := checkPHPFPM(false); c.Status != StatusOK {
			t.Errorf("PHP %s: EXPECTED: ok ACTUAL: %s %q PROBLEM CONFIRMED", v, c.Status, c.Message)
		} else {
			t.Logf("PHP %s OK", v)
		}
	}
}

// F73268: the advice for an inactive ufw enabled it with 80 and 443 allowed
// only; ufw denies the rest, so following it over SSH locked the server.
func TestInactiveFirewallAdviceKeepsSSH(t *testing.T) {
	saveAndRestoreHooks(t)
	execCommandFn = fakeCmd("Status: inactive\n")
	orig := sshdConfigFile
	t.Cleanup(func() { sshdConfigFile = orig })
	sshdConfigFile = filepath.Join(t.TempDir(), "missing")
	if c := checkFirewall(); !strings.Contains(c.HowTo, "80,443/tcp") || !strings.Contains(c.HowTo, "ufw enable") {
		t.Fatalf("control: %q", c.HowTo)
	}
	t.Log("CONTROL OK")
	c := checkFirewall()
	ssh, enable := strings.Index(c.HowTo, "ufw allow 22/tcp"), strings.Index(c.HowTo, "ufw enable")
	if ssh < 0 || ssh > enable {
		t.Fatalf("EXPECTED: SSH allowed before ufw enable ACTUAL: %q PROBLEM CONFIRMED", c.HowTo)
	}
	cfg := filepath.Join(t.TempDir(), "sshd_config")
	if err := os.WriteFile(cfg, []byte("Port 2222\nPort 22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sshdConfigFile = cfg
	if c := checkFirewall(); !strings.Contains(c.HowTo, "ufw allow 22/tcp && sudo ufw allow 2222/tcp && sudo ufw allow 80,443/tcp") {
		t.Fatalf("configured ports: %q", c.HowTo)
	}
}
