package cli

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

// F73714: the doctor told Debian and Ubuntu users to install php-mysqli, a
// package that does not exist.
func TestDoctorNamesTheMySQLPackage(t *testing.T) {
	orig := doctorExecCommand
	defer func() { doctorExecCommand = orig }()
	run := func(mods string) cliCheck {
		doctorExecCommand = func(string, ...string) *exec.Cmd { return exec.Command("echo", mods) }
		return checkCLI_PHPModules()
	}
	if c := run("mysqli curl gd mbstring xml"); c.status != "ok" {
		t.Fatalf("control: %+v", c)
	}
	if c := run("gd mbstring xml"); c.howTo != "sudo apt install php-mysql php-curl" {
		t.Errorf("howTo %q", c.howTo)
	}
}

// F73715: Apache on Red Hat runs as httpd; the setup stopped, disabled and
// removed "apache2" there, and Apache kept ports 80 and 443.
func TestRunningHttpdIsStoppedAsHttpd(t *testing.T) {
	origGOOS, origLook, origCmd := conflictsRuntimeGOOS, conflictsExecLookPath, conflictsExecCommand
	defer func() {
		conflictsRuntimeGOOS, conflictsExecLookPath, conflictsExecCommand = origGOOS, origLook, origCmd
	}()
	conflictsRuntimeGOOS = "linux"
	conflictsExecLookPath = func(string) (string, error) { return "", errors.New("not found") }
	for _, bin := range []string{"apache2", "httpd"} {
		conflictsExecCommand = func(name string, args ...string) *exec.Cmd {
			if name == "pidof" && args[0] == bin {
				return exec.Command("echo", "4242")
			}
			return exec.Command("false")
		}
		if got := DetectConflicts(); len(got) != 1 || got[0].Service != bin || got[0].PID != "4242" {
			t.Errorf("%s running: %+v", bin, got)
		}
	}
}

// F73716: `uwas php config` listed the settings in another order on every call.
func TestPHPConfigOrderIsFixed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"f":"1","b":"1","e":"1","a":"1","d":"1","c":"1"}`))
	}))
	defer srv.Close()
	for range 5 {
		out := captureStdout(t, func() {
			if err := (&PHPCommand{}).Run([]string{"config", "8.4", "--api-url", srv.URL}); err != nil {
				t.Error(err)
			}
		})
		if got := strings.Join(strings.Fields(out), ""); !strings.Contains(got, "a1b1c1d1e1f1") {
			t.Fatalf("order: %s", out)
		}
	}
}
