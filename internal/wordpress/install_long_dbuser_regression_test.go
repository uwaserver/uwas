package wordpress

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

// F72951: the default MySQL account was the schema name, up to 35 characters,
// while MySQL refuses account names over 32 (ERROR 1470): a long host could
// never be installed without an explicit db_user.
func TestInstallDefaultDBUserFitsMySQLLimit(t *testing.T) {
	snap := saveHooks()
	defer restoreHooks(snap)
	oldExists := databaseExistsFn
	defer func() { databaseExistsFn = oldExists }()
	databaseExistsFn = func(string) bool { return false }
	httpGetFn = func(string) (*http.Response, error) { return nil, errors.New("offline") }
	execLookPathFn = func(n string) (string, error) {
		if n == "mysql" {
			return n, nil
		}
		return "", os.ErrNotExist
	}
	install := func(req InstallRequest) (name, user string) {
		sql := filepath.Join(t.TempDir(), "sql")
		execCommandFn = func(name string, _ ...string) *exec.Cmd {
			if name == "mysql" {
				return exec.Command("sh", "-c", `cat >> "$0"`, sql)
			}
			return exec.Command("false")
		}
		req.WebRoot, req.DBPass = t.TempDir(), "pw"
		r := Install(req)
		b, _ := os.ReadFile(sql)
		m := regexp.MustCompile(`CREATE USER IF NOT EXISTS '([^']*)'`).FindSubmatch(b)
		if m == nil || string(m[1]) != r.DBUser {
			t.Fatalf("created account does not match result %q:\n%s", r.DBUser, b)
		}
		return r.DBName, r.DBUser
	}
	if n, u := install(InstallRequest{Domain: "example.com"}); n != "wp_example_com" || u != n {
		t.Fatalf("short host changed: %q %q", n, u)
	}
	// Same first 32 characters: the accounts must fit and stay apart.
	n1, u1 := install(InstallRequest{Domain: "shop.a-rather-long-customer-name.example.com"})
	_, u2 := install(InstallRequest{Domain: "shop.a-rather-long-customer-name.example.org"})
	if len(u1) > 32 || len(u2) > 32 || u1 == u2 {
		t.Fatalf("accounts %q and %q", u1, u2)
	}
	if n1 != sanitizeDBName("shop.a-rather-long-customer-name.example.com") {
		t.Fatalf("schema name changed: %q", n1)
	}
	if _, u := install(InstallRequest{Domain: "example.com", DBUser: "chosen"}); u != "chosen" {
		t.Fatalf("explicit db_user replaced by %q", u)
	}
}
