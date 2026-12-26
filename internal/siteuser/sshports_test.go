package siteuser

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSSHPorts(t *testing.T) {
	for _, tc := range []struct {
		name, main, dropIn string
		want               []int
	}{
		{"nothing set", "#Port 2222\nPermitRootLogin no\n", "", []int{22}},
		{"one port", "Port 2222\n", "", []int{2222}},
		{"several, other spellings", "port=2222\nPORT = \"2200\" # admin\nPort 22\n", "", []int{22, 2200, 2222}},
		{"drop-in", "Include sshd_config.d/*.conf\n", "Port 2222\n", []int{2222}},
		{"a Match in the drop-in ends with it", "Include sshd_config.d/*.conf\nPort 2222\n", "Match User x\n", []int{2222}},
		{"after Match", "Port 2222\nMatch User x\nPort 9\n", "", []int{2222}},
		{"address with its own port", "Port 2222\nListenAddress 192.0.2.1:2200\n", "", []int{2200}},
		{"addresses with and without", "ListenAddress [2001:db8::1]:2200\nListenAddress 2001:db8::2\nPort 2222\n", "", []int{2200, 2222}},
		{"loopback only", "ListenAddress 127.0.0.1:2200\nListenAddress ::1\nListenAddress localhost\n", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			main := filepath.Join(dir, "sshd_config")
			if err := os.Mkdir(filepath.Join(dir, "sshd_config.d"), 0o755); err != nil {
				t.Fatal(err)
			}
			for p, body := range map[string]string{main: tc.main, filepath.Join(dir, "sshd_config.d", "10.conf"): tc.dropIn} {
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := SSHPorts(main); !slices.Equal(got, tc.want) {
				t.Errorf("SSHPorts = %v, want %v", got, tc.want)
			}
		})
	}
	if got := SSHPorts(filepath.Join(t.TempDir(), "none")); got != nil {
		t.Errorf("missing file: %v, want nil", got)
	}
}
