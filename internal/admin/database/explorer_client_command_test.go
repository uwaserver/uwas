package database

import (
	"net/http"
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
