package phpmanager

// #127: a domain on the shared system php-fpm socket cannot have php.ini
// settings of its own (php-fpm keeps a PHP_ADMIN_VALUE one request sets for
// the requests after it, whatever domain they are for). php.pool: dedicated
// gives the domain a worker of its own, and an install whose binary is
// php-fpm must be able to start one.

import (
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func fakeSystemSocket(t *testing.T) {
	t.Helper()
	origStat, origDial := osStat, netDialTimeout
	t.Cleanup(func() { osStat, netDialTimeout = origStat, origDial })
	osStat = func(name string) (os.FileInfo, error) {
		if strings.Contains(name, "php8.4-fpm.sock") {
			return os.Stat(".")
		}
		return nil, os.ErrNotExist
	}
	netDialTimeout = func(string, string, time.Duration) (net.Conn, error) { return mockConn{}, nil }
}

func TestDedicatedPoolSkipsSystemSocket(t *testing.T) {
	fakeSystemSocket(t)
	m := New(testLogger())
	m.installations = []PHPInstall{{Version: "8.4.19", Binary: "/nonexistent/php-cgi", SAPI: "cgi-fcgi"}}

	shared, err := m.AssignDomain("shared.test", "8.4")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(shared.ListenAddr, "unix:") || shared.Dedicated || shared.DedicatedRequested {
		t.Fatalf("shared domain: %+v", shared)
	}

	m.SetDomainPool("own.test", true)
	own, err := m.AssignDomain("own.test", "8.4")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := net.SplitHostPort(own.ListenAddr); err != nil || strings.HasPrefix(own.ListenAddr, "unix:") {
		t.Fatalf("dedicated domain got %q, want a port of its own", own.ListenAddr)
	}
	if !own.Dedicated || !own.DedicatedRequested {
		t.Fatalf("dedicated domain: %+v", own)
	}

	// The choice outlives an unassignment, like the domain's config.
	m.UnassignDomain("own.test")
	if !m.DomainPoolDedicated("own.test") {
		t.Fatal("pool choice lost on unassign")
	}
	m.SetDomainPool("own.test", false)
	back, err := m.AssignDomain("own.test", "8.4")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(back.ListenAddr, "unix:") || back.Dedicated {
		t.Fatalf("back to shared: %+v", back)
	}
}

func TestDomainWorkerWithFPMBinary(t *testing.T) {
	origStat := osStat
	t.Cleanup(func() { osStat = origStat })
	osStat = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }

	m := New(testLogger())
	m.installations = []PHPInstall{{Version: "8.4.19", Binary: "/usr/sbin/php-fpm8.4", SAPI: "fpm-fcgi"}}
	m.SetDomainPool("site.test", true)
	if _, err := m.AssignDomainWithRoot("site.test", "8.4", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := m.SetDomainConfig("site.test", "memory_limit", "384M"); err != nil {
		t.Fatal(err)
	}
	var gotName string
	var gotArgs []string
	m.execCommand = func(name string, args ...string) *exec.Cmd {
		gotName, gotArgs = name, args
		return exec.Command("sleep", "30")
	}
	if err := m.StartDomain("site.test"); err != nil {
		t.Fatal(err)
	}
	addr := m.RunningAddrForDomain("site.test")

	if gotName != "/usr/sbin/php-fpm8.4" {
		t.Fatalf("binary %q", gotName)
	}
	joined := strings.Join(gotArgs, " ")
	if strings.Contains(joined, "-b ") {
		t.Fatalf("php-fpm started with -b, which it rejects: %v", gotArgs)
	}
	argAfter := func(flag string) string {
		for i, a := range gotArgs {
			if a == flag && i+1 < len(gotArgs) {
				return gotArgs[i+1]
			}
		}
		return ""
	}
	poolConf, iniPath := argAfter("--fpm-config"), argAfter("-c")
	if poolConf == "" || iniPath == "" || !strings.Contains(joined, "--nodaemonize") {
		t.Fatalf("args %v", gotArgs)
	}
	pool, err := os.ReadFile(poolConf)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"listen = " + addr + "\n", "pm = ondemand\n", "daemonize = no\n"} {
		if !strings.Contains(string(pool), want) {
			t.Errorf("pool config lacks %q:\n%s", want, pool)
		}
	}
	ini, err := os.ReadFile(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := lastINIValue(string(ini), "memory_limit"); v != "384M" {
		t.Errorf("memory_limit in the worker ini = %q, want 384M", v)
	}

	if err := m.StopDomain("site.test"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{poolConf, iniPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s left behind after stop (%v)", p, err)
		}
	}
}

// A listen address that would add directives to the pool file is refused.
func TestWriteDomainFPMPoolRejectsInjection(t *testing.T) {
	if _, err := writeDomainFPMPool("site.test", "127.0.0.1:9001\nuser = root"); err == nil {
		t.Fatal("listen address with a newline accepted")
	}
}
