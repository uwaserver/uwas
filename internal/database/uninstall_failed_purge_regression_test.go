package database

import (
	"os/exec"
	"strings"
	"testing"
)

// F73043: a failed package removal (dpkg locked, broken dependencies) was
// ignored: the data was deleted, the packages stayed, and the panel said
// "uninstalled".
func TestUninstallServiceStopsWhenPackagesStay(t *testing.T) {
	for _, tc := range []struct{ tool, sub string }{{"apt", "purge"}, {"dnf", "remove"}} {
		t.Run(tc.tool, func(t *testing.T) {
			saveHooks(t)
			runtimeGOOS = "linux"
			execLookPathFn = lookPathFound(tc.tool)
			osStatFn = fakeStatAlways
			var removed []string
			osRemoveAllFn = func(p string) error { removed = append(removed, p); return nil }

			execCommandFn = fakeCmd("done", 0)
			if _, err := UninstallService(); err != nil || len(removed) == 0 {
				t.Fatalf("control: %v, removed %v", err, removed)
			}
			t.Log("CONTROL OK")

			removed = nil
			execCommandFn = fakeCmdRouter(map[string]cmdRoute{
				tc.tool + " " + tc.sub: {stdout: "E: Could not get lock /var/lib/dpkg/lock-frontend", exitCode: 100},
			}, cmdRoute{})
			_, err := UninstallService()
			if err == nil || len(removed) > 0 {
				t.Errorf("EXPECTED: an error, data kept\nACTUAL: err=%v, removed %v\nPROBLEM CONFIRMED", err, removed)
			}
			if err != nil && !strings.Contains(err.Error(), "Could not get lock") {
				t.Errorf("error %q does not say why", err)
			}
		})
	}
}

// apt purges nothing when one of the names is missing from its lists, so only
// packages that are on the system may be named.
func TestUninstallServiceNamesOnlyPresentPackages(t *testing.T) {
	saveHooks(t)
	runtimeGOOS = "linux"
	execLookPathFn = lookPathFound("apt")
	osStatFn = fakeStatAlways
	osRemoveAllFn = noopRemoveAll
	purged := ""
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		switch {
		case name == "dpkg-query":
			return exec.Command("sh", "-c", `printf 'installed mariadb-server\nconfig-files mysql-common\nnot-installed mysql-client\n'; exit 1`)
		case name == "apt" && args[0] == "purge":
			purged = strings.Join(args[2:], " ")
			if strings.Contains(purged, "mysql-server") {
				return exec.Command("sh", "-c", "echo 'E: Unable to locate package mysql-server'; exit 100")
			}
		}
		return exec.Command("true")
	}
	if _, err := UninstallService(); err != nil || purged != "mariadb-server mysql-common" {
		t.Errorf("purged %q, %v", purged, err)
	}
}
