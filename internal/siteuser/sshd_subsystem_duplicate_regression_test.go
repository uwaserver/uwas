package siteuser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73121: sshd up to 9.x refuses to start on a second "Subsystem sftp" line
// ("Subsystem 'sftp' already defined"). Only the exact spelling
// "Subsystem sftp internal-sftp" was recognised, so a config using tabs (the
// OpenSSH default layout), more spaces or another keyword case got a second one.
func TestEnsureSFTPConfigKeepsOneSubsystem(t *testing.T) {
	snap := saveHooks()
	t.Cleanup(func() { restoreHooks(snap) })
	execCommandFn = fakeExecCommand
	run := func(t *testing.T, initial string) (active []string) {
		t.Helper()
		sshdConfigPath = filepath.Join(t.TempDir(), "sshd_config")
		if err := os.WriteFile(sshdConfigPath, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := ensureSFTPConfig("uwas-a--test", "/var/www/a.test", "/public_html"); err != nil {
			t.Fatal(err)
		}
		out, _ := os.ReadFile(sshdConfigPath)
		if !hasMatchUserLine(string(out), "uwas-a--test") {
			t.Errorf("no Match block:\n%s", out)
		}
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(strings.Replace(line, "=", " ", 1))
			if len(f) > 2 && strings.EqualFold(f[0], "Subsystem") && f[1] == "sftp" {
				active = append(active, strings.Join(f[2:], " "))
			}
		}
		return active
	}
	if got := run(t, "Subsystem\tsftp\t/usr/lib/openssh/sftp-server\n"); len(got) != 1 || got[0] != "internal-sftp" {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK: the distribution default is replaced")
	for name, tc := range map[string]struct{ in, want string }{
		"tabs":              {"Port 22\nSubsystem\tsftp\tinternal-sftp\n", "internal-sftp"},
		"options kept":      {"Subsystem  sftp  internal-sftp -f AUTH -l INFO\n", "internal-sftp -f AUTH -l INFO"},
		"lower-case":        {"subsystem sftp /usr/lib/openssh/sftp-server\n", "internal-sftp"},
		"equals sign":       {"Subsystem=sftp internal-sftp\n", "internal-sftp"},
		"only commented":    {"#Subsystem sftp internal-sftp\nPort 22\n", "internal-sftp"},
		"none":              {"Port 22\n", "internal-sftp"},
		"other subsystem":   {"Subsystem netconf /usr/bin/sftp-netconf\n", "internal-sftp"},
		"commented default": {"# Subsystem sftp internal-sftp\nSubsystem sftp /usr/libexec/sftp-server\n", "internal-sftp"},
	} {
		t.Run(name, func(t *testing.T) {
			got := run(t, tc.in)
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("EXPECTED: one Subsystem sftp, %q\nACTUAL: %q\nPROBLEM CONFIRMED", tc.want, got)
			}
		})
	}
	if !t.Failed() {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}
