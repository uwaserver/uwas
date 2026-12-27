package database

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// F73099: dropping a database also drops the account named after it, which may
// be the account another site's database was created with.
func TestDropDatabaseKeepsAccountUsedByAnotherDatabase(t *testing.T) {
	drop := func(otherGrants string) string {
		saveHooks(t)
		var batch string
		runMySQLFn = func(sql string) (string, error) {
			switch {
			case strings.Contains(sql, "COUNT(*) FROM mysql.db"):
				return otherGrants + "\n", nil
			case strings.Contains(sql, "DROP DATABASE"):
				batch = sql
			}
			return "", nil
		}
		if err := DropDatabase("shop", "shop", "localhost"); err != nil {
			t.Fatal(err)
		}
		return batch
	}
	const dropUser = "DROP USER IF EXISTS 'shop'@'localhost'"
	if b := drop("0"); !strings.Contains(b, dropUser) || !strings.Contains(b, "DROP DATABASE IF EXISTS `shop`") {
		t.Fatalf("control: the unused account must go with its database: %s", b)
	}
	t.Log("CONTROL OK")
	b := drop("1") // 'shop'@'localhost' also holds a grant on another site's database
	t.Logf("EXPECTED: account kept, database dropped\nACTUAL: account dropped=%v", strings.Contains(b, dropUser))
	if strings.Contains(b, dropUser) {
		t.Fatal("PROBLEM CONFIRMED: the account of another database was dropped")
	}
	if !strings.Contains(b, "DROP DATABASE IF EXISTS `shop`") {
		t.Fatalf("the database itself must still be dropped: %s", b)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73100: the forced uninstall purged every package with "mysql" in its name,
// PHP's MySQL extension and other programs' MySQL modules among them.
func TestForceUninstallLeavesOtherProgramsMySQLModules(t *testing.T) {
	saveHooks(t)
	runtimeGOOS = "linux"
	osMkdirAllFn = noopMkdirAll
	osRemoveAllFn = noopRemoveAll
	osStatFn = fakeStatNever
	execLookPathFn = lookPathFound("dpkg")
	var purged []string
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		if name == "dpkg" && len(args) == 3 && args[1] == "--purge" {
			purged = append(purged, args[2])
		}
		if name == "dpkg" && args[0] == "-l" {
			return exec.Command("printf", "%s", "ii  mariadb-server  1  amd64  DB\nii  mysql-common  5  all  c\n"+
				"ii  libmariadb3:amd64  1  amd64  c\nii  default-mysql-client  1  all  c\n"+
				"ii  php8.3-mysql  8.3  amd64  PHP\nii  postfix-mysql  3  amd64  m\nii  libdbd-mysql-perl  4  amd64  p\n")
		}
		return exec.Command("true")
	}
	if _, err := ForceUninstall(); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(purged, " ")
	for _, p := range []string{"mariadb-server", "mysql-common", "default-mysql-client"} {
		if !strings.Contains(got, p) {
			t.Fatalf("control: the database package %s must be purged, got %q", p, got)
		}
	}
	t.Log("CONTROL OK")
	// libmariadb3 is what postfix-mysql and libdbd-mysql-perl link against.
	const want = "mariadb-server mysql-common default-mysql-client"
	t.Logf("EXPECTED: %s\nACTUAL:   %s", want, got)
	if got != want {
		t.Fatal("PROBLEM CONFIRMED: packages of other programs were purged")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73101: a database dropped from a container left its account and the grants
// on its name behind. The same name could not be created again ("user already
// exists"), and an account with another name kept full access to whatever is
// created under that name later (F11600 on the native server).
func TestDockerDropDatabaseRemovesAccountAndGrants(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake docker")
	}
	run := func(image, otherGrants string) string {
		saveDockerHook(t)
		log := filepath.Join(t.TempDir(), "sql.log")
		dockerExecCommandFn = func(_ string, args ...string) *exec.Cmd {
			if args[0] == "inspect" {
				return exec.Command("echo", image)
			}
			return exec.Command("sh", "-c", `sql=$(cat); printf '%s\n' "$sql" >> "$1"
case "$sql" in
*"COUNT(*) FROM mysql.db"*) echo "$2";;
*"FROM mysql.db WHERE"*) printf 'app\t%%\tesc\nwriter\t%%\tesc\n';;
esac`, "sh", log, otherGrants)
		}
		if err := DockerDBDropDatabase("web", "app"); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(log)
		return string(b)
	}
	maria := run("mariadb:11", "0")
	if !strings.Contains(maria, "DROP DATABASE IF EXISTS `app`") {
		t.Fatalf("control: %s", maria)
	}
	t.Log("CONTROL OK")
	shared := run("mariadb:11", "1")
	pg := run("postgres:16", "0")
	okUser := strings.Contains(maria, "DROP USER IF EXISTS 'app'@'%'")
	okGrant := strings.Contains(maria, "REVOKE ALL PRIVILEGES ON `app`.* FROM 'writer'@'%'")
	okPG := strings.Contains(pg, `DROP ROLE IF EXISTS "app"`)
	t.Logf("EXPECTED: account removed, other grant revoked, role removed\nACTUAL: %v %v %v", okUser, okGrant, okPG)
	if !okUser || !okGrant || !okPG {
		t.Fatal("PROBLEM CONFIRMED: the dropped database left its account or grants behind")
	}
	if strings.Contains(shared, "DROP USER") {
		t.Fatalf("an account used by another database must stay: %s", shared)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73100: the client libraries that stay depend on mariadb-common and
// mysql-common, which are purged with the server. Without them apt refuses every
// later install, so they are put back once /etc/mysql is gone.
func TestForceUninstallRepairsDependenciesOfKeptPackages(t *testing.T) {
	saveHooks(t)
	runtimeGOOS = "linux"
	osMkdirAllFn = noopMkdirAll
	osStatFn = func(string) (os.FileInfo, error) { return nil, nil }
	execLookPathFn = lookPathFound("dpkg", "apt")
	var steps []string
	osRemoveAllFn = func(p string) error { steps = append(steps, "rm "+p); return nil }
	fail := false
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		steps = append(steps, name+" "+strings.Join(args, " "))
		if name == "dpkg" && args[0] == "-l" {
			return exec.Command("printf", "%s", "ii  mariadb-common  1  all  c\nii  libmariadb3:amd64  1  amd64  c\n")
		}
		if name == "apt" && args[0] == "--fix-broken" && fail {
			return exec.Command("sh", "-c", "echo no network; exit 100")
		}
		return exec.Command("true")
	}
	if _, err := ForceUninstall(); err != nil {
		t.Fatal(err)
	}
	index := func(step string) int { return slices.Index(steps, step) }
	purge, conf, fix, auto := index("dpkg --force-all --purge mariadb-common"), index("rm /etc/mysql"),
		index("apt --fix-broken install -y"), index("apt autoremove -y")
	if purge < 0 || conf < purge || auto < conf {
		t.Fatalf("control: unexpected steps %q", steps)
	}
	if fix < conf || auto < fix {
		t.Fatalf("dependencies not repaired between the cleanup and autoremove: %q", steps)
	}
	fail = true
	if out, err := ForceUninstall(); err == nil || !strings.Contains(out, "no network") {
		t.Fatalf("a failed repair must be reported, got err=%v log=%q", err, out)
	}
}
