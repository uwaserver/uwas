package wordpress

import (
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/database"
)

// installRun runs Install with the download failing, so only the database step
// matters, and returns the programs that were started.
func installRun(t *testing.T, req InstallRequest, have string, run func(name string, args ...string) *exec.Cmd) (InstallResult, []string) {
	t.Helper()
	snap := saveHooks()
	t.Cleanup(func() { restoreHooks(snap) })
	runtimeGOOS = "windows" // no PHP packages, no chown
	var started []string
	execLookPathFn = func(bin string) (string, error) {
		if bin == have {
			return "/usr/bin/" + bin, nil
		}
		return "", errors.New("not found")
	}
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		started = append(started, name)
		return run(name, args...)
	}
	httpGetFn = func(string) (*http.Response, error) { return nil, errors.New("offline") }
	req.Domain, req.WebRoot, req.DBPass = "shop.test", t.TempDir(), "pw"
	return Install(req), started
}

// F73298: only a client called "mysql" was looked for. MariaDB's own packages
// call it "mariadb", and there WordPress was installed without a database.
func TestInstallUsesMariaDBClient(t *testing.T) {
	res, started := installRun(t, InstallRequest{}, "mysql", fakeCmd("0\n"))
	if strings.Contains(res.Output, "MySQL setup failed") || !strings.Contains(strings.Join(started, " "), "mysql") {
		t.Fatalf("control: %v\n%s", started, res.Output)
	}
	t.Log("CONTROL OK: the mysql client is used")
	res, started = installRun(t, InstallRequest{}, "mariadb", fakeCmd("0\n"))
	if strings.Contains(res.Output, "setup failed") || !strings.Contains(strings.Join(started, " "), "mariadb") {
		t.Errorf("EXPECTED: the mariadb client creates the database\nACTUAL: %v\n%s\nPROBLEM CONFIRMED", started, res.Output)
	}
}

// F73298: a Docker database is offered on the page, but the account was made on
// the server of this machine, and the site could never connect.
func TestInstallCreatesDatabaseInDocker(t *testing.T) {
	oldList, oldCreate := dockerDBsFn, dockerCreateDBFn
	t.Cleanup(func() { dockerDBsFn, dockerCreateDBFn = oldList, oldCreate })
	dockerDBsFn = func() ([]database.DockerDBContainer, error) {
		return []database.DockerDBContainer{
			{Name: "uwas-db-pg", Engine: database.EnginePostgreSQL, Port: 5433, Running: true},
			{Name: "uwas-db-main", Engine: database.EngineMariaDB, Port: 3307, Running: true},
		}, nil
	}
	var made []string
	dockerCreateDBFn = func(container, db, user, pass string) (*database.CreateResult, error) {
		made = append(made, container, db, user, pass)
		return &database.CreateResult{}, nil
	}
	res, started := installRun(t, InstallRequest{DBHost: "127.0.0.1:3307"}, "mysql", fakeCmd("0\n"))
	if got := strings.Join(made, " "); got != "uwas-db-main wp_shop_test wp_shop_test pw" || len(started) != 0 {
		t.Errorf("EXPECTED: wp_shop_test created in uwas-db-main\nACTUAL: container %q, local clients %v\n%s\nPROBLEM CONFIRMED", got, started, res.Output)
	}
	// A server elsewhere cannot be prepared from here, and is not faked locally.
	made = nil
	res, started = installRun(t, InstallRequest{DBHost: "db.example.net"}, "mysql", fakeCmd("0\n"))
	if len(made)+len(started) != 0 || !strings.Contains(res.Output, "db.example.net") {
		t.Errorf("remote host: %v %v\n%s", made, started, res.Output)
	}
	// Control: the native server by address, with its default port.
	if _, started = installRun(t, InstallRequest{DBHost: "127.0.0.1:3306"}, "mysql", fakeCmd("0\n")); len(started) == 0 {
		t.Error("native server by address not used")
	}
}
