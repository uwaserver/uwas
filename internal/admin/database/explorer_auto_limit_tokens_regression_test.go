package database

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F73015: the auto-LIMIT was switched off by the word LIMIT anywhere in the
// text, so the whole result was buffered, and one statement ending in ";" was
// refused as several.
func TestExploreQueryDecidesOnTopLevelTokens(t *testing.T) {
	sent := ""
	orig := runExplorerQuery
	runExplorerQuery = func(sql string) (string, error) { sent = sql; return "a\n1\n", nil }
	t.Cleanup(func() { runExplorerQuery = orig })

	const limited = "\nLIMIT 100"
	for sql, want := range map[string]string{ // "" = refused with 403
		// controls
		"SELECT a FROM t":                           "SELECT a FROM t" + limited,
		"SELECT a FROM t limit 7":                   "SELECT a FROM t limit 7",
		"SELECT a FROM t WHERE b IN (1) LIMIT 5, 7": "SELECT a FROM t WHERE b IN (1) LIMIT 5, 7",
		"SHOW TABLES":                               "SHOW TABLES",
		// LIMIT that does not bound the statement
		"SELECT a FROM t WHERE n='no limit'":                  "SELECT a FROM t WHERE n='no limit'" + limited,
		`SELECT a FROM t WHERE n="limit 5"`:                   `SELECT a FROM t WHERE n="limit 5"` + limited,
		"SELECT a FROM t -- limit 5":                          "SELECT a FROM t -- limit 5" + limited,
		"SELECT a FROM t /* LIMIT 5 */":                       "SELECT a FROM t /* LIMIT 5 */" + limited,
		"SELECT `limit` FROM t":                               "SELECT `limit` FROM t" + limited,
		"SELECT t.limit FROM t":                               "SELECT t.limit FROM t" + limited,
		"SELECT @limit":                                       "SELECT @limit" + limited,
		"SELECT x.a FROM (SELECT a FROM t LIMIT 5) x, y":      "SELECT x.a FROM (SELECT a FROM t LIMIT 5) x, y" + limited,
		"SELECT x.a FROM (SELECT a FROM t LIMIT 5) x LIMIT 9": "SELECT x.a FROM (SELECT a FROM t LIMIT 5) x LIMIT 9",
		// one statement, terminated
		"SELECT 1;":                     "SELECT 1" + limited,
		"SELECT a FROM t LIMIT 5 ; ":    "SELECT a FROM t LIMIT 5",
		"SHOW TABLES;":                  "SHOW TABLES",
		"SELECT a FROM t WHERE n='a;b'": "SELECT a FROM t WHERE n='a;b'" + limited,
		// a second statement, or a ";" the client could read as one
		"SELECT 1; DROP TABLE t":                       "",
		"SELECT 1;DROP TABLE t;":                       "",
		"SELECT 1;;":                                   "",
		"SELECT 1; -- x":                               "",
		"SELECT 1; /* x */":                            "",
		"SELECT 1 /* x */; DROP TABLE t":               "",
		"SELECT 'a'; DROP TABLE t":                     "",
		"SELECT '''; DROP TABLE t; -- '; DROP TABLE t": "",
		"SELECT 1 /* a; b */":                          "",
		"SELECT 1 -- a; DROP TABLE t":                  "",
		`SELECT '\'; DROP TABLE t; -- '`:               "", // ends early under NO_BACKSLASH_ESCAPES
		// the write guards still apply to a terminated statement
		"SELECT 1 INTO OUTFILE '/tmp/x';":            "",
		"SELECT 1 /**/INTO/**/DUMPFILE '/tmp/x';":    "",
		"SELECT a FROM t FOR UPDATE;":                "",
		"SELECT load_file('/etc/passwd');":           "",
		"SELECT a FROM (SELECT load_file('/x') a) t": "",
		"SELECT 1 /*!INTO OUTFILE '/tmp/x'*/;":       "",
		"EXPLAIN ANALYZE DELETE FROM t;":             "",
		"DROP TABLE t;":                              "",
	} {
		sent = ""
		body, _ := json.Marshal(map[string]any{"sql": sql})
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		r.SetPathValue("db", "shopdb")
		w := httptest.NewRecorder()
		New(readonlyTestDeps{}).ExploreQuery(w, r)
		if want == "" {
			if w.Code != http.StatusForbidden || sent != "" {
				t.Errorf("%s: status %d, want 403; sent %q", sql, w.Code, sent)
			}
			continue
		}
		if got := strings.TrimPrefix(sent, "USE `shopdb`;\n"); w.Code != http.StatusOK || got != want {
			t.Errorf("%s: status %d, sent %q, want %q", sql, w.Code, got, want)
		}
	}
}
