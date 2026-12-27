package doctor

import (
	"errors"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// stubConfigLoads makes every config path load without a problem.
func stubConfigLoads(t *testing.T) {
	t.Helper()
	orig := configLoadFn
	t.Cleanup(func() { configLoadFn = orig })
	configLoadFn = func(string) (*config.Config, error) { return &config.Config{}, nil }
}

// F73076: the panel's Doctor called any existing config file OK, also one the
// server cannot start with; `uwas doctor` loads it.
func TestCheckConfigFileLoadsTheConfig(t *testing.T) {
	saveAndRestoreHooks(t)
	osStatFn = fileStat("/etc/uwas/uwas.yaml")
	stubConfigLoads(t)
	if c := checkConfigFile("/etc/uwas/uwas.yaml"); c.Status != StatusOK {
		t.Fatalf("control: %+v", c)
	}
	t.Log("CONTROL OK")
	configLoadFn = func(string) (*config.Config, error) { return nil, errors.New("yaml: line 7: bad indent") }
	for _, path := range []string{"/etc/uwas/uwas.yaml", ""} {
		c := checkConfigFile(path)
		t.Logf("EXPECTED: fail, line 7\nACTUAL: %s %q", c.Status, c.Message)
		if c.Status != StatusFail || !strings.Contains(c.Message, "line 7") {
			t.Fatal("PROBLEM CONFIRMED: a config that does not load is reported as OK")
		}
	}
	configLoadFn = func(string) (*config.Config, error) {
		return &config.Config{Warnings: []string{"unknown key foo"}}, nil
	}
	if c := checkConfigFile("/etc/uwas/uwas.yaml"); c.Status != StatusWarn || !strings.Contains(c.Message, "foo") {
		t.Fatalf("ignored setting: %+v", c)
	}
}

// F73076: the socket file a killed or removed php-fpm left behind hid the
// running one of another version, and --fix started the wrong service.
func TestCheckPHPFPMLooksPastDeadSocket(t *testing.T) {
	saveAndRestoreHooks(t)
	osStatFn = fakeStat(map[string]bool{"/run/php/php8.5-fpm.sock": true, "/run/php/php8.3-fpm.sock": true})
	alive := "php8.5"
	netDialTimeoutFn = func(_, addr string, _ time.Duration) (net.Conn, error) {
		if alive != "" && strings.Contains(addr, alive) {
			return fakeConn{}, nil
		}
		return nil, net.ErrClosed
	}
	var started []string
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		if len(args) == 2 && args[0] == "start" {
			started = append(started, args[1])
		}
		return fakeCmd("")(name, args...)
	}
	if c := checkPHPFPM(false); c.Status != StatusOK {
		t.Fatalf("control: %+v", c)
	}
	t.Log("CONTROL OK")
	alive = "php8.3"
	for _, fix := range []bool{false, true} {
		c := checkPHPFPM(fix)
		t.Logf("EXPECTED: ok, php8.3\nACTUAL: %s %q started=%v", c.Status, c.Message, started)
		if c.Status != StatusOK || !strings.Contains(c.Message, "php8.3") || len(started) != 0 {
			t.Fatal("PROBLEM CONFIRMED: a dead socket hides the running php-fpm")
		}
	}
	// None answers: still a failure, and the hint names that socket's service.
	alive = ""
	if c := checkPHPFPM(false); c.Status != StatusFail || !strings.Contains(c.HowTo, "php8.5-fpm") {
		t.Fatalf("all dead: %+v", c)
	}
}
