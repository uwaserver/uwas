package siteuser

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSSHSocketPorts(t *testing.T) {
	const unit = "[Socket]\nListenStream=0.0.0.0:22\nListenStream=[::]:22\nAccept=no\n"
	for _, tc := range []struct {
		name  string
		files map[string]string // below etc/, run/ and lib/
		off   bool
		want  []int
	}{
		{"packaged unit", map[string]string{"lib/ssh.socket": unit}, false, []int{22}},
		{"not enabled", map[string]string{"lib/ssh.socket": unit}, true, nil},
		{"drop-in replaces", map[string]string{"lib/ssh.socket": unit, "etc/ssh.socket.d/port.conf": "[Socket]\nListenStream=\nListenStream=2222\n"}, false, []int{2222}},
		{"drop-in adds", map[string]string{"lib/ssh.socket": unit, "run/ssh.socket.d/addresses.conf": "[Socket]\nListenStream = [::]:2200\n"}, false, []int{22, 2200}},
		{"etc hides the same name", map[string]string{"lib/ssh.socket": unit, "run/ssh.socket.d/a.conf": "ListenStream=2200\n", "etc/ssh.socket.d/a.conf": "ListenStream=2222\n"}, false, []int{22, 2222}},
		{"etc unit wins", map[string]string{"lib/ssh.socket": unit, "etc/ssh.socket": "ListenStream=2022\n"}, false, []int{2022}},
		{"loopback, path and comment", map[string]string{"lib/ssh.socket": "ListenStream=127.0.0.1:23\nListenStream=/run/ssh.sock\nListenStream=vsock::24\n#ListenStream=25\nListenStream=22\n"}, false, []int{22}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			orig := systemdUnitDirs
			systemdUnitDirs = []string{filepath.Join(dir, "etc"), filepath.Join(dir, "run"), filepath.Join(dir, "lib")}
			t.Cleanup(func() { systemdUnitDirs = orig })
			write := func(name, data string) {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for name, data := range tc.files {
				write(name, data)
			}
			if !tc.off {
				write("etc/sockets.target.wants/ssh.socket", "")
			}
			if got := SSHSocketPorts(); !slices.Equal(got, tc.want) {
				t.Errorf("SSHSocketPorts = %v, want %v", got, tc.want)
			}
		})
	}
}
