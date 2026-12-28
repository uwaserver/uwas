//go:build linux

package terminal

import (
	"os"
	"os/user"
	"strings"
	"testing"
	"time"
)

// F73270: systemd starts a root service without $HOME, and the session shell
// inherited that: `git config --global` answered "fatal: $HOME not set" and
// composer refused to run, though the same commands work over SSH.
func TestSessionHasHomeWhenServiceHasNone(t *testing.T) {
	run := func(home string, set bool) string {
		t.Helper()
		t.Setenv("HOME", home) // restores the original afterwards
		if !set {
			os.Unsetenv("HOME")
		}
		s := tdDial(t, &Handler{Shell: "/bin/sh"})
		defer s.stop()
		// env, not $HOME: only an exported variable reaches programs.
		if err := s.cli.writeFrame([]byte("env | sed -n 's/^HOME=/GOT:/p'; echo E''ND\n")); err != nil {
			t.Fatal(err)
		}
		return s.cli.readTextUntil(t, "END", 10*time.Second)
	}
	if out := run("/tmp/own-home", true); !strings.Contains(out, "GOT:/tmp/own-home") {
		t.Fatalf("control: HOME of the service not kept: %q", out)
	}
	t.Log("CONTROL OK")
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		t.Skip("no home directory for this account")
	}
	if out := run("", false); !strings.Contains(out, "GOT:"+u.HomeDir) {
		t.Fatalf("PROBLEM CONFIRMED: EXPECTED HOME=%s ACTUAL %q", u.HomeDir, out)
	}
}
