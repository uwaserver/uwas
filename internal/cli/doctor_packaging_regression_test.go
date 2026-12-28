package cli

import (
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// F73398, F73399: `uwas doctor` took the MariaDB client for a stopped server and
// did not know the database unit and php-fpm packaging of Red Hat and Remi.
func TestDoctorCLIKnowsServerPackaging(t *testing.T) {
	c, l, s, d := doctorExecCommand, doctorExecLookPath, doctorOsStat, doctorDial
	t.Cleanup(func() { doctorExecCommand, doctorExecLookPath, doctorOsStat, doctorDial = c, l, s, d })
	var active string
	var ran []string
	var have map[string]bool
	doctorExecCommand = func(name string, args ...string) *exec.Cmd {
		line := strings.Join(append([]string{name}, args...), " ")
		ran = append(ran, line)
		if active != "" && line == "systemctl is-active "+active {
			return exec.Command("printf", "active\n")
		}
		if name == "systemctl" && args[0] == "is-active" {
			return exec.Command("false")
		}
		return exec.Command("true")
	}
	doctorExecLookPath = func(f string) (string, error) {
		if have[f] {
			return "/fake/" + f, nil
		}
		return "", exec.ErrNotFound
	}
	doctorOsStat = func(p string) (os.FileInfo, error) {
		if have[p] {
			return os.Stat(os.DevNull)
		}
		return nil, os.ErrNotExist
	}
	doctorDial = func(string) (net.Conn, error) {
		a, b := net.Pipe()
		b.Close()
		return a, nil
	}
	set := func(unit string, names ...string) {
		active, ran, have = unit, nil, map[string]bool{}
		for _, n := range names {
			have[n] = true
		}
	}
	check := func(what string, got cliCheck, status, text string) {
		t.Helper()
		if got.status != status || !strings.Contains(got.message+" "+got.howTo+" "+got.fix, text) {
			t.Errorf("%s: EXPECTED: %s %q\nACTUAL: %+v\nPROBLEM CONFIRMED", what, status, text, got)
		}
	}

	set("mariadb", "mariadb", "mariadbd")
	if got := checkCLI_MySQL(false); got.status != "ok" {
		t.Fatalf("control: running MariaDB: %+v", got)
	}
	set("", "mariadb", "mariadbd")
	check("control: stopped MariaDB", checkCLI_MySQL(false), "fail", "start mariadb")
	set("", "mysqld")
	check("control: stopped MySQL", checkCLI_MySQL(false), "fail", "start mysql")
	if t.Failed() {
		t.FailNow()
	}
	t.Log("CONTROL OK")

	set("", "mariadb", "mysql")
	check("client only", checkCLI_MySQL(true), "warn", "Not installed")
	if joined := strings.Join(ran, "\n"); strings.Contains(joined, "systemctl start") {
		t.Errorf("client only: EXPECTED: nothing started\nACTUAL: %s\nPROBLEM CONFIRMED", joined)
	}
	set("mysqld", "mysqld")
	check("MySQL on Red Hat", checkCLI_MySQL(false), "ok", "Running")
	set("", "mysqld", "/usr/lib/systemd/system/mysqld.service")
	check("stopped MySQL on Red Hat", checkCLI_MySQL(false), "fail", "start mysqld")

	set("", "/run/php-fpm/www.sock", "php-fpm")
	check("php-fpm on Red Hat", checkCLI_PHPFPM(false), "ok", "/run/php-fpm/www.sock")
	set("", "php-fpm")
	check("stopped php-fpm on Red Hat", checkCLI_PHPFPM(false), "fail", "start php-fpm")
	set("", "/opt/remi/php83/root/usr/sbin/php-fpm")
	check("stopped php-fpm of Remi", checkCLI_PHPFPM(false), "fail", "start php83-php-fpm")
}
