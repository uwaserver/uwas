package database

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F73010: the server runs what stands inside /*! ... */ and MariaDB's
// /*M! ... */, but the read-only guards skipped it as a comment, so a file
// write, a row lock or EXPLAIN ANALYZE of a DELETE reached the server through
// the read-only console.
func TestExploreQueryRefusesExecutableComments(t *testing.T) {
	sent := ""
	orig := runExplorerQuery
	runExplorerQuery = func(sql string) (string, error) { sent = sql; return "a\n1\n", nil }
	t.Cleanup(func() { runExplorerQuery = orig })

	for sql, want := range map[string]int{
		// controls: an ordinary comment, a hint and the text inside a string stay allowed
		"SELECT 1 /* note */":                            http.StatusOK,
		"/* note */ SELECT 1":                            http.StatusOK,
		"SELECT /*+ NO_INDEX_MERGE(t) */ a FROM t":       http.StatusOK,
		"SELECT '/*!x*/'":                                http.StatusOK,
		"SELECT 1 INTO OUTFILE '/tmp/x'":                 http.StatusForbidden,
		"SELECT 1 /*!INTO OUTFILE '/tmp/x'*/":            http.StatusForbidden,
		"SELECT 1 /*!50000 INTO DUMPFILE '/tmp/x'*/":     http.StatusForbidden,
		"SELECT 1 /*M!100100 INTO OUTFILE '/tmp/x'*/":    http.StatusForbidden,
		"SELECT a FROM t /*!FOR UPDATE*/":                http.StatusForbidden,
		"SELECT /*!LOAD_FILE('/etc/passwd')*/":           http.StatusForbidden,
		"EXPLAIN /*!ANALYZE*/ DELETE FROM t":             http.StatusForbidden,
		"/*!50000 SET GLOBAL general_log=1 */ SELECT 1":  http.StatusForbidden,
		"/* a */ /*!SET GLOBAL general_log=1*/ SELECT 1": http.StatusForbidden,
	} {
		sent = ""
		body, _ := json.Marshal(map[string]any{"sql": sql})
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		r.SetPathValue("db", "shopdb")
		w := httptest.NewRecorder()
		New(readonlyTestDeps{}).ExploreQuery(w, r)
		if w.Code != want {
			t.Errorf("%s: status %d, want %d; sent to the server: %q", sql, w.Code, want, sent)
		}
	}
}
