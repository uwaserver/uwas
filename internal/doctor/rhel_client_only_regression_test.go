package doctor

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// hostWith fakes a host holding the given programs and files, whose active
// units are the given ones; ran collects the commands that change something.
func hostWith(t *testing.T, have, active []string, ran *[]string) {
	saveAndRestoreHooks(t)
	execLookPathFn = func(f string) (string, error) {
		if slices.Contains(have, f) {
			return "/usr/bin/" + f, nil
		}
		return "", exec.ErrNotFound
	}
	osStatFn = func(p string) (os.FileInfo, error) {
		if slices.Contains(have, p) {
			return os.Stat("/")
		}
		return nil, os.ErrNotExist
	}
	osMkdirAllFn = func(p string, _ os.FileMode) error { *ran = append(*ran, "mkdir "+p); return nil }
	timeSleepFn = func(time.Duration) {}
	netDialTimeoutFn = func(_, addr string, _ time.Duration) (net.Conn, error) {
		if slices.Contains(active, addr) {
			c, _ := net.Pipe()
			return c, nil
		}
		return nil, errors.New("refused")
	}
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		line := name + " " + strings.Join(args, " ")
		if name == "systemctl" && args[0] == "is-active" {
			if slices.Contains(active, args[1]) {
				return fakeOutputCmd("active\n", 0)
			}
			return fakeOutputCmd("inactive\n", 3)
		}
		if name == "systemctl" && args[0] == "cat" {
			return fakeOutputCmd("", 1)
		}
		*ran = append(*ran, line)
		return fakeOutputCmd("", 1)
	}
}

// F73317: the client tools alone were taken for a broken server, which
// auto-fix then "repaired" with apt and new directories.
func TestDoctorClientOnlyHostIsNotABrokenServer(t *testing.T) {
	var ran []string
	hostWith(t, []string{"mysql", "mysqld"}, nil, &ran)
	if c := checkMySQL(false); c.Status != StatusFail || !strings.Contains(c.Message, "not running") {
		t.Fatalf("control: stopped server: %+v", c)
	}
	t.Log("CONTROL OK")
	for _, fix := range []bool{false, true} {
		ran = nil
		hostWith(t, []string{"mysql", "mariadb", "apt", "dpkg"}, nil, &ran)
		if c := checkMySQL(fix); c.Status != StatusWarn || len(ran) != 0 {
			t.Errorf("EXPECTED: autofix=%v: a warning and nothing run\nACTUAL: %+v, ran %q\nPROBLEM CONFIRMED", fix, c, ran)
		}
	}
}

// F73318: MySQL's unit on RHEL and its rebuilds is mysqld.
func TestDoctorKnowsTheMysqldUnit(t *testing.T) {
	var ran []string
	hostWith(t, []string{"mysql"}, []string{"mysql"}, &ran)
	if c := checkMySQL(true); c.Status != StatusOK {
		t.Fatalf("control: %+v", c)
	}
	t.Log("CONTROL OK")
	hostWith(t, []string{"mysql", "/usr/libexec/mysqld"}, []string{"mysqld"}, &ran)
	if c := checkMySQL(true); c.Status != StatusOK || len(ran) != 0 {
		t.Errorf("EXPECTED: running\nACTUAL: %+v, ran %q\nPROBLEM CONFIRMED", c, ran)
	}
}

// F73318: PHP as Red Hat, Fedora and Remi package it was "No PHP-FPM or
// PHP-CGI found", with apt as the cure.
func TestDoctorFindsPHPOnRHEL(t *testing.T) {
	var ran []string
	hostWith(t, []string{"/run/php/php8.3-fpm.sock"}, []string{"/run/php/php8.3-fpm.sock"}, &ran)
	if c := checkPHPFPM(false); c.Status != StatusOK {
		t.Fatalf("control: Debian: %+v", c)
	}
	hostWith(t, []string{"apt"}, nil, &ran)
	if c := checkPHPFPM(false); c.Status != StatusFail || !strings.Contains(c.HowTo, "apt install") {
		t.Fatalf("control: no PHP: %+v", c)
	}
	t.Log("CONTROL OK")
	for _, sock := range []string{"/run/php-fpm/www.sock", "/var/opt/remi/php83/run/php-fpm/www.sock"} {
		hostWith(t, []string{sock}, []string{sock}, &ran)
		if c := checkPHPFPM(false); c.Status != StatusOK {
			t.Errorf("EXPECTED: %s: running\nACTUAL: %+v\nPROBLEM CONFIRMED", sock, c)
		}
	}
	// Installed only: the same answers as for Debian's packages.
	for _, tc := range []struct {
		have   string
		status Status
		howTo  string
	}{
		{"php-fpm", StatusFail, "systemctl start php-fpm "},
		{"/opt/remi/php83/root/usr/sbin/php-fpm", StatusFail, "systemctl start php83-php-fpm "},
		{"php-cgi", StatusWarn, "dnf install php-fpm"},
		{"php83-cgi", StatusWarn, "dnf install php83-php-fpm"},
	} {
		hostWith(t, []string{tc.have, "dnf"}, nil, &ran)
		if c := checkPHPFPM(false); c.Status != tc.status || !strings.Contains(c.HowTo, tc.howTo) {
			t.Errorf("EXPECTED: %s: %v, %q\nACTUAL: %+v\nPROBLEM CONFIRMED", tc.have, tc.status, tc.howTo, c)
		}
	}
	hostWith(t, []string{"dnf"}, nil, &ran)
	if c := checkPHPFPM(false); c.Status != StatusFail || strings.Contains(c.HowTo, "apt") || !strings.Contains(c.HowTo, "dnf install") {
		t.Errorf("EXPECTED: dnf advice\nACTUAL: %+v\nPROBLEM CONFIRMED", c)
	}
}
