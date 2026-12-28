package cli

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

// F73046: `uwas doctor` read the wrong things: the df header instead of the
// usage, only PHP 8.2-8.4 sockets and any leftover socket file as a running
// php-fpm, "libxml" as the xml module, an empty DNS answer as success, and no
// MySQL at all.
func TestDoctorReportsRealState(t *testing.T) {
	c, l, s, d := doctorExecCommand, doctorExecLookPath, doctorOsStat, doctorDial
	t.Cleanup(func() { doctorExecCommand, doctorExecLookPath, doctorOsStat, doctorDial = c, l, s, d })

	var out map[string]string // command (and first arguments) -> stdout
	var ran []string
	var bins, socks, live string
	doctorExecCommand = func(name string, args ...string) *exec.Cmd {
		line := strings.Join(append([]string{name}, args...), " ")
		ran = append(ran, line)
		for k, v := range out {
			if strings.HasPrefix(line, k) {
				return exec.Command("printf", "%s", v)
			}
		}
		return exec.Command("false")
	}
	doctorExecLookPath = func(f string) (string, error) {
		if strings.Contains(bins, "["+f+"]") {
			return "/fake/" + f, nil
		}
		return "", exec.ErrNotFound
	}
	doctorOsStat = func(p string) (os.FileInfo, error) {
		if socks != "" && strings.Contains(p, socks) {
			return os.Stat(os.DevNull)
		}
		return nil, os.ErrNotExist
	}
	doctorDial = func(p string) (net.Conn, error) {
		if live != "" && strings.Contains(p, live) {
			a, b := net.Pipe()
			b.Close()
			return a, nil
		}
		return nil, &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	}
	set := func(b, sock, l string, o map[string]string) { bins, socks, live, out, ran = b, sock, l, o, nil }
	df := func(pct string) map[string]string {
		return map[string]string{"df": "Filesystem      Size  Used Avail Use% Mounted on\n/dev/sda1        50G   49G    1G  " + pct + " /\n"}
	}
	check := func(name string, got cliCheck, status, message string) {
		t.Helper()
		if got.status != status || !strings.Contains(got.message, message) {
			t.Errorf("%s: EXPECTED: %s %q\nACTUAL: %s %q\nPROBLEM CONFIRMED", name, status, message, got.status, got.message)
		}
	}

	set("", "php8.3-fpm.sock", "php8.3-fpm.sock", nil)
	if got := checkCLI_PHPFPM(false); got.status != "ok" {
		t.Fatalf("control: running php8.3-fpm: %+v", got)
	}
	t.Log("CONTROL OK")

	set("", "", "", df("42%"))
	check("disk", checkCLI_Disk(), "ok", "42% used")
	set("", "", "", df("92%"))
	check("nearly full disk", checkCLI_Disk(), "warn", "92% used")
	set("", "", "", df("98%"))
	check("full disk", checkCLI_Disk(), "fail", "98% used")

	set("[php-fpm8.5]", "php8.5-fpm.sock", "php8.5-fpm.sock", nil)
	check("PHP 8.5", checkCLI_PHPFPM(false), "ok", "8.5")
	set("[php-fpm8.4]", "php8.4-fpm.sock", "", nil)
	check("leftover socket", checkCLI_PHPFPM(false), "fail", "not running")
	set("[php-fpm8.4]", "php8.4-fpm.sock", "", map[string]string{"systemctl start": ""})
	if got := checkCLI_PHPFPM(true); got.status != "fixed" || len(ran) != 1 || ran[0] != "systemctl start php8.4-fpm" {
		t.Errorf("fix: %+v, ran %v; want php8.4-fpm started", got, ran)
	}
	doctorDial = func(string) (net.Conn, error) { return nil, errors.New("permission denied") }
	set("", "php8.4-fpm.sock", "", nil)
	check("socket this user may not open", checkCLI_PHPFPM(false), "ok", "8.4")

	set("", "", "", map[string]string{"php -m": "[PHP Modules]\ncurl\ngd\nlibxml\nmbstring\nmysqli\n"})
	check("xml", checkCLI_PHPModules(), "warn", "xml")

	set("", "", "", map[string]string{"dig": ""})
	check("no DNS answer", checkCLI_DNS(), "fail", "resolve")

	set("[mysqld]", "", "", map[string]string{"systemctl is-active mysql": "active\n"})
	check("MySQL", checkCLI_MySQL(false), "ok", "Running")
	set("[mysqld]", "", "", map[string]string{"systemctl start mysql": ""})
	if got := checkCLI_MySQL(true); got.status != "fixed" || !strings.Contains(got.fix, "start mysql") {
		t.Errorf("fix MySQL: %+v, ran %v", got, ran)
	}
	set("[mariadb][mariadbd]", "", "", map[string]string{"systemctl is-active mariadb": "inactive\n"})
	check("stopped MariaDB", checkCLI_MySQL(false), "fail", "Not running")
}
