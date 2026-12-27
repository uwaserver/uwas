package phpmanager

import (
	"os/exec"
	"strings"
	"testing"
)

// F73267: `dnf module enable php:remi-X` refuses to switch from another enabled
// stream, so the second PHP version could not be installed on RHEL, Rocky and
// AlmaLinux. The phpXY-php-* packages install side by side without a module.
func TestSecondPHPBranchInstallsOnRHELFamily(t *testing.T) {
	origGOOS, origRead, origExec := runtimeGOOSInstall, readOSRelease, installExecCommand
	t.Cleanup(func() { runtimeGOOSInstall, readOSRelease, installExecCommand = origGOOS, origRead, origExec })
	runtimeGOOSInstall = "linux"
	readOSRelease = func() ([]byte, error) { return []byte("ID=\"almalinux\"\nVERSION_ID=\"9.6\"\n"), nil }
	stream, installed := "", ""
	installExecCommand = func(name string, args ...string) *exec.Cmd {
		line := name + " " + strings.Join(args, " ")
		if _, s, ok := strings.Cut(line, "dnf module enable -y php:"); ok {
			if stream != "" && stream != s {
				return exec.Command("sh", "-c", "echo 'Error: It is not possible to switch enabled streams of a module' >&2; exit 1")
			}
			stream = s
		}
		if strings.HasPrefix(line, "dnf install -y php") {
			installed += " " + args[2]
		}
		return exec.Command("true")
	}
	if _, err := RunInstall("8.3"); err != nil || !strings.Contains(installed, "php83-php-cgi") {
		t.Fatalf("control: %v %q", err, installed)
	}
	t.Log("CONTROL OK")
	if out, err := RunInstall("8.4"); err != nil || !strings.Contains(installed, "php84-php-cgi") {
		t.Fatalf("EXPECTED: PHP 8.4 installed next to 8.3 ACTUAL: %v\n%s\nPROBLEM CONFIRMED", err, out)
	}
}
