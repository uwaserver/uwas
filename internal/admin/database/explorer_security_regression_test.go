package database

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// F72701: ExploreQuery must inspect scanSQL tokens so inline block comments
// and extra whitespace cannot bypass EXPLAIN ANALYZE, INTO OUTFILE/DUMPFILE,
// FOR UPDATE/LOCK IN SHARE MODE, or backtick-quoted LOAD_FILE guards.
func TestExploreQueryRejectsCommentAndWhitespaceBypasses(t *testing.T) {
	orig := runExplorerQuery
	executed := false
	runExplorerQuery = func(string) (string, error) {
		executed = true
		return "ok\n1\n", nil
	}
	t.Cleanup(func() { runExplorerQuery = orig })

	h := New(&readonlyTestDeps{})
	blocked := []string{
		"EXPLAIN/**/ANALYZE DELETE FROM users",
		"EXPLAIN /* comment */ ANALYZE UPDATE users SET a = 1",
		"SELECT 1 INTO  OUTFILE '/tmp/pwn'",
		"SELECT 1 INTO/**/DUMPFILE '/tmp/pwn'",
		"SELECT * FROM t FOR  UPDATE",
		"SELECT * FROM t FOR/**/UPDATE",
		"SELECT * FROM t LOCK  IN  SHARE  MODE",
		"SELECT `LOAD_FILE`('/etc/passwd')",
	}
	for _, sql := range blocked {
		executed = false
		body, _ := json.Marshal(map[string]any{"sql": sql})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/databases/appdb/explore", bytes.NewReader(body))
		req.SetPathValue("db", "appdb")
		rec := httptest.NewRecorder()
		h.ExploreQuery(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("ExploreQuery(%q): status = %d, want 403 (body=%s)", sql, rec.Code, rec.Body.String())
		}
		if executed {
			t.Errorf("ExploreQuery(%q): reached runExplorerQuery despite forbidden clause", sql)
		}
	}

	// Control: string literal containing forbidden phrase is still allowed.
	executed = false
	body, _ := json.Marshal(map[string]any{"sql": "SELECT 'INTO OUTFILE' AS note"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/databases/appdb/explore", bytes.NewReader(body))
	req.SetPathValue("db", "appdb")
	rec := httptest.NewRecorder()
	h.ExploreQuery(rec, req)
	if rec.Code != http.StatusOK || !executed {
		t.Errorf("control SELECT failed: status=%d executed=%v body=%s", rec.Code, executed, rec.Body.String())
	}
}

// F72702: checkWriteStatement must reject backtick-quoted LOAD_FILE calls.
func TestCheckWriteStatementRejectsBacktickLoadFile(t *testing.T) {
	for _, sql := range []string{
		"INSERT INTO t SELECT `LOAD_FILE`('/etc/shadow')",
		"UPDATE t SET v = `load_file`('/etc/passwd')",
	} {
		if _, _, err := checkWriteStatement(sql); err == nil {
			t.Errorf("checkWriteStatement(%q) accepted backtick-quoted LOAD_FILE", sql)
		}
	}
	// Control: normal backtick-quoted column name remains allowed.
	if _, _, err := checkWriteStatement("UPDATE t SET `directory` = '/var/www' WHERE id = 1"); err != nil {
		t.Errorf("legitimate backtick column rejected: %v", err)
	}
}
