package cli

import (
	"os"
	"strings"
	"testing"
)

// F73266: the CLI did not know the newer PHP branches: `uwas doctor` called a
// running php8.6-fpm "Not installed", and the first start offered to install
// PHP next to an installed 8.5 or 8.6.
func TestCLIKnowsNewestPHPBranches(t *testing.T) {
	origStat, origLook := doctorOsStat, doctorExecLookPath
	t.Cleanup(func() { doctorOsStat, doctorExecLookPath = origStat, origLook })
	doctorExecLookPath = func(string) (string, error) { return "", os.ErrNotExist }
	noPHPInstalledEnv(t)
	for _, v := range []string{"8.4", "8.5", "8.6"} {
		sock := t.TempDir() // any FileInfo
		doctorOsStat = func(name string) (os.FileInfo, error) {
			if name == "/run/php/php"+v+"-fpm.sock" {
				return os.Stat(sock)
			}
			return nil, os.ErrNotExist
		}
		if c := checkCLI_PHPFPM(false); c.status != "ok" {
			t.Errorf("doctor, PHP %s: EXPECTED: ok ACTUAL: %s %q PROBLEM CONFIRMED", v, c.status, c.message)
		}
		for _, bin := range []string{"php-cgi" + v, "php-fpm" + v} {
			conflictsExecLookPath = func(file string) (string, error) {
				if file == bin {
					return "/usr/bin/" + bin, nil
				}
				return "", os.ErrNotExist
			}
			out := captureStdout(t, func() { feedStdin(t, "s\n", OfferPHPInstall) })
			if strings.Contains(out, "No PHP") {
				t.Errorf("first start with %s: EXPECTED: no offer ACTUAL: offered to install PHP PROBLEM CONFIRMED", bin)
			}
		}
		if v == "8.4" && !t.Failed() {
			t.Log("CONTROL OK")
		}
	}
}

func TestOfferPHPInstallListsNewestBranch(t *testing.T) {
	noPHPInstalledEnv(t)
	origRun := phpRunInstall
	t.Cleanup(func() { phpRunInstall = origRun })
	got := ""
	phpRunInstall = func(v string) (string, error) { got = v; return "", nil }
	for choice, want := range map[string]string{"8.3": "8.3", "8.6": "8.6", "5": "8.2"} {
		out := captureStdout(t, func() { feedStdin(t, choice+"\ny\n", OfferPHPInstall) })
		if got != want || !strings.Contains(out, "PHP 8.6") {
			t.Errorf("choice %s: EXPECTED: %s and 8.6 listed ACTUAL: %s listed=%v", choice, want, got, strings.Contains(out, "PHP 8.6"))
		}
	}
}
