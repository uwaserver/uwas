package database

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The explorer feeds the statement to the mysql/mariadb client over stdin, and
// the client acts on its own backslash commands anywhere outside a string
// literal: "\! cmd" runs cmd in a shell (as the UWAS process, i.e. root),
// "\T file" tees output to a file, "\. file" sources one. A "read-only"
// SELECT therefore ran shell commands for any admin, without the PIN that the
// web terminal asks for. Proven against mariadb 11 with
//
//	printf 'USE mysql;\nSELECT 1 \\! echo SHELL-RAN-$(id -u)\n' | mariadb --batch
//
// which prints SHELL-RAN-0 before the result.
func TestExploreQueryRefusesClientCommands(t *testing.T) {
	for _, sql := range []string{
		`SELECT 1 \! id`,
		`SELECT 1\! touch /tmp/x`,
		`SHOW TABLES \T /etc/cron.d/x`,
		`SELECT 1 \. /root/.my.cnf`,
		`SELECT 1 -- \! id`,
		"SELECT `a` \\! id",
	} {
		if got := exploreStatus(t, sql); got != http.StatusForbidden {
			t.Errorf("%q: status %d, want 403", sql, got)
		}
	}
	// A backslash inside a string literal is an escape, not a command.
	for _, sql := range []string{
		`SELECT 'a\'b \! not a command'`,
		`SELECT "x\\" AS y`,
	} {
		if got := exploreStatus(t, sql); got == http.StatusForbidden {
			t.Errorf("%q: refused (403), want it to reach the client", sql)
		}
	}
}

// The query console reports the first output line as the column names, so it
// must run with the header kept: with RunSQL (--skip-column-names) the first
// row was shown as the header and dropped from the rows.
func TestExploreQueryReportsHeaderAndAllRows(t *testing.T) {
	orig := runExplorerQuery
	runExplorerQuery = func(string) (string, error) {
		return "option_id\toption_name\n1\tsiteurl\n2\thome\n", nil
	}
	t.Cleanup(func() { runExplorerQuery = orig })
	body := `{"sql":"SELECT option_id, option_name FROM wp_options"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/database/explore/shop/query", strings.NewReader(body))
	r.SetPathValue("db", "shop")
	w := httptest.NewRecorder()
	New(readonlyTestDeps{}).ExploreQuery(w, r)
	want := `{"columns":["option_id","option_name"],"count":2,"rows":[["1","siteurl"],["2","home"]]}`
	if got := strings.TrimSpace(w.Body.String()); got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}
