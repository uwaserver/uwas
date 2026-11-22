package doctor

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F69300: Doctor auto-fix (POST /api/v1/doctor/fix runs inside the serving
// UWAS) stopped and disabled any active nginx/apache, even one fronting another
// application on 8080 while UWAS itself held 80/443.
func TestConflictingServicesIgnoresServerOffWebPorts(t *testing.T) {
	saveAndRestoreHooks(t)
	runtimeGOOS = "linux"
	listing := `LISTEN 0 4096 0.0.0.0:80 0.0.0.0:* users:(("uwas",pid=900,fd=7))
LISTEN 0 4096 [::]:443 [::]:* users:(("uwas",pid=900,fd=8))
LISTEN 0 511 0.0.0.0:8080 0.0.0.0:* users:(("nginx",pid=1201,fd=6),("nginx",pid=1202,fd=6))
`
	var stopped []string
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		switch {
		case name == "ss":
			return fakeOutputCmd(listing, 0)
		case name == "systemctl" && len(args) == 2 && args[0] == "is-active":
			if args[1] == "nginx" {
				return fakeOutputCmd("active\n", 0)
			}
			return fakeOutputCmd("inactive\n", 3)
		case name == "systemctl" && len(args) == 2:
			stopped = append(stopped, args[0]+" "+args[1])
		}
		return fakeOutputCmd("", 0)
	}

	c := checkConflictingServices(true)
	if len(stopped) > 0 || c.Status != StatusOK {
		t.Fatalf("nginx on :8080 was treated as a 80/443 conflict: status=%s stopped=%v msg=%q", c.Status, stopped, c.Message)
	}

	// Control: the same nginx on :80 is a conflict and is stopped.
	listing = `LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=1201,fd=6))` + "\n"
	c = checkConflictingServices(true)
	if c.Status != StatusFixed || strings.Join(stopped, ",") != "stop nginx,disable nginx" {
		t.Fatalf("nginx on :80 not stopped: status=%s stopped=%v", c.Status, stopped)
	}
}

// F69301: certificates live in one <domain>/ directory each (cert.pem +
// key.pem) next to account.key; the count was entries/2.
func TestSSLCertsCountsDomainDirectories(t *testing.T) {
	storage := t.TempDir()
	if err := os.WriteFile(filepath.Join(storage, "account.key"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"a.example", "b.example", "c.example", "d.example"} {
		if err := os.MkdirAll(filepath.Join(storage, d), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"cert.pem", "key.pem"} {
			if err := os.WriteFile(filepath.Join(storage, d, f), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	c := checkSSLCerts(writeDoctorConfig(t, storage, ""))
	if c.Status != StatusOK || !strings.Contains(c.Message, "4 certificate(s)") {
		t.Fatalf("got %s %q, want 4 certificate(s)", c.Status, c.Message)
	}
}

// F69302: the domains count follows the loader — *.yml counts, dot-files
// (editor locks) and directories do not.
func TestDomainsDirCountsWhatTheLoaderReads(t *testing.T) {
	saveAndRestoreHooks(t)
	osReadDirFn = func(string) ([]fs.DirEntry, error) {
		return []fs.DirEntry{
			fakeDirEntry{name: "a.test.yaml"},
			fakeDirEntry{name: "b.test.yml"},
			fakeDirEntry{name: ".#a.test.yaml"},
			fakeDirEntry{name: "old.yaml", isDir: true},
		}, nil
	}
	if c := checkDomainsDir(""); !strings.Contains(c.Message, "2 domain(s)") {
		t.Fatalf("got %q, want 2 domain(s)", c.Message)
	}
}
