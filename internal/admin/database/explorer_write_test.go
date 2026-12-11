package database

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckWriteStatement(t *testing.T) {
	allowed := []string{
		"UPDATE wp_options SET option_value='https://example.test' WHERE option_name IN ('siteurl','home')",
		"update wp_options set option_value = 'a:1:{s:3:\"foo\";s:3:\"bar\";}' where option_id = 1;",
		"INSERT INTO wp_users (user_login, user_pass) VALUES ('admin2', MD5('x'))",
		"DELETE FROM wp_usermeta WHERE umeta_id = 9",
		"REPLACE INTO t VALUES (1)",
		"TRUNCATE TABLE wp_actionscheduler_logs",
		"CREATE TABLE t2 (id INT PRIMARY KEY) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
		"CREATE TABLE t3 (id INT) ENGINE = 'MyISAM'",
		"CREATE UNIQUE INDEX ix ON t (a)",
		"ALTER TABLE wp_posts ENGINE=InnoDB",
		"DROP TABLE IF EXISTS old_table",
		"RENAME TABLE a TO b",
		"OPTIMIZE TABLE wp_posts, wp_postmeta",
		"OPTIMIZE NO_WRITE_TO_BINLOG TABLE wp_posts",
		"REPAIR TABLE wp_options",
		"CHECK TABLE wp_options",
		"UPDATE wp_posts\nSET post_status = 'draft'\nWHERE ID = 4",
	}
	for _, sql := range allowed {
		if _, _, err := checkWriteStatement(sql); err != nil {
			t.Errorf("refused %q: %v", sql, err)
		}
	}
	refused := []string{
		"SELECT * FROM wp_users",
		"SET GLOBAL general_log = 1",
		"USE mysql",
		"GRANT ALL ON *.* TO 'x'@'%'",
		"CREATE USER 'x'@'%' IDENTIFIED BY 'y'",
		"DROP DATABASE shop",
		"CREATE DATABASE x",
		"CREATE VIEW v AS SELECT 1",
		"CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1",
		"CREATE PROCEDURE p() SELECT 1",
		"LOAD DATA INFILE '/etc/passwd' INTO TABLE t",
		"INSERT INTO t SELECT LOAD_FILE('/etc/shadow')",
		"INSERT INTO t VALUES (1) \\! id",
		"UPDATE t SET a = 1; DROP TABLE t",
		"UPDATE t SET a = 1 -- note",
		"UPDATE t SET a = 1 /*!50000 , b = 2 */",
		"CREATE TABLE t (a INT) ENGINE=CONNECT TABLE_TYPE=DOS FILE_NAME='/etc/passwd'",
		"CREATE TABLE t (a INT) DATA DIRECTORY = '/tmp'",
		"CREATE TABLE f (a INT) ENGINE=FEDERATED CONNECTION='mysql://u@h/db/t'",
		"FLUSH PRIVILEGES",
		"INSERT INTO t SELECT 'x\\' FROM blog.wp_users WHERE '1'",
		"UPDATE t SET a = 'it\\'s'",
		"",
	}
	for _, sql := range refused {
		if _, _, err := checkWriteStatement(sql); err == nil {
			t.Errorf("accepted %q", sql)
		}
	}
}

func TestCrossDatabaseRef(t *testing.T) {
	dbs := []string{"shop", "blog", "mysql"}
	cases := map[string]string{
		"UPDATE shop.t SET a = 1":                                "",
		"UPDATE t SET t.a = 1":                                   "",
		"UPDATE `shop`.`t` SET `t`.`a` = 1.5":                    "",
		"INSERT INTO t SELECT * FROM blog.wp_users":              "blog",
		"INSERT INTO t SELECT * FROM `mysql`.`user`":             "mysql",
		"UPDATE t JOIN BLOG.wp_users u SET t.a = u.ID":           "BLOG",
		"INSERT INTO t SELECT * FROM performance_schema.threads": "performance_schema",
		"RENAME TABLE t TO blog.t":                               "blog",
		"UPDATE t SET a = 'blog.x'":                              "",
		"UPDATE t SET a = shop.t.b":                              "",
	}
	for sql, want := range cases {
		sc, err := scanSQL(sql)
		if err != nil {
			t.Fatalf("%q: %v", sql, err)
		}
		if got := crossDatabaseRef(sc, "shop", dbs); got != want {
			t.Errorf("%q: got %q, want %q", sql, got, want)
		}
	}
}

type writeDeps struct {
	readonlyTestDeps
	pin    bool
	audits []string
}

func (d *writeDeps) RequirePin(w http.ResponseWriter, _ *http.Request) bool {
	if !d.pin {
		http.Error(w, `{"error":"pin_required"}`, http.StatusForbidden)
	}
	return d.pin
}
func (d *writeDeps) RecordAudit(_ *http.Request, action, detail string, ok bool) {
	d.audits = append(d.audits, action+"|"+detail+"|"+map[bool]string{true: "ok", false: "fail"}[ok])
}

func execWrite(t *testing.T, d *writeDeps, db, sql string, run func(string) (string, error)) (*httptest.ResponseRecorder, []string) {
	t.Helper()
	var sent []string
	orig := runExplorerSQL
	runExplorerSQL = func(s string) (string, error) {
		sent = append(sent, s)
		if s == "SHOW DATABASES" {
			return "information_schema\nmysql\nshop\nblog\n", nil
		}
		return run(s)
	}
	t.Cleanup(func() { runExplorerSQL = orig })
	body, _ := json.Marshal(map[string]string{"sql": sql})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/database/explore/"+db+"/execute", strings.NewReader(string(body)))
	r.SetPathValue("db", db)
	w := httptest.NewRecorder()
	New(d).ExploreExecute(w, r)
	return w, sent
}

// #183: one write statement with its affected-row count.
func TestExploreExecuteRunsOneStatementAndReportsAffectedRows(t *testing.T) {
	d := &writeDeps{pin: true}
	w, sent := execWrite(t, d, "shop", "UPDATE wp_options\nSET option_value='x'\nWHERE option_name='home';",
		func(string) (string, error) { return rowCountMarker + "\t2\n", nil })
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var resp struct {
		Affected  int64      `json:"affected"`
		Statement string     `json:"statement"`
		Rows      [][]string `json:"rows"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Affected != 2 || resp.Statement != "UPDATE" || len(resp.Rows) != 0 {
		t.Errorf("response %+v", resp)
	}
	want := "USE `shop`;\nUPDATE wp_options SET option_value='x' WHERE option_name='home';\nSELECT '" + rowCountMarker + "', ROW_COUNT();\n"
	if len(sent) != 2 || sent[1] != want {
		t.Errorf("sent %q\nwant %q", sent, want)
	}
	if len(d.audits) != 1 || !strings.HasSuffix(d.audits[0], "|ok") || !strings.HasPrefix(d.audits[0], "database.explore_write|shop: UPDATE, affected 2") {
		t.Errorf("audit %v", d.audits)
	}
}

func TestExploreExecuteKeepsResultRows(t *testing.T) {
	w, _ := execWrite(t, &writeDeps{pin: true}, "shop", "OPTIMIZE TABLE wp_posts",
		func(string) (string, error) {
			return "shop.wp_posts\toptimize\tstatus\tOK\n" + rowCountMarker + "\t-1\n", nil
		})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"affected":-1`) || !strings.Contains(w.Body.String(), `"optimize"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestExploreExecuteRefusals(t *testing.T) {
	never := func(s string) (string, error) {
		t.Errorf("statement reached the client: %q", s)
		return "", nil
	}
	if w, sent := execWrite(t, &writeDeps{pin: false}, "shop", "DELETE FROM t", never); w.Code != http.StatusForbidden || len(sent) != 0 {
		t.Errorf("no PIN: %d, sent %v", w.Code, sent)
	}
	if w, _ := execWrite(t, &writeDeps{pin: true}, "mysql", "DELETE FROM user", never); w.Code != http.StatusBadRequest {
		t.Errorf("system schema: %d", w.Code)
	}
	d := &writeDeps{pin: true}
	w, _ := execWrite(t, d, "shop", "INSERT INTO t SELECT * FROM blog.wp_users", never)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "another database") {
		t.Errorf("cross-database: %d %s", w.Code, w.Body)
	}
	if len(d.audits) != 1 || !strings.HasSuffix(d.audits[0], "|fail") {
		t.Errorf("refusal not audited: %v", d.audits)
	}
	if w, _ := execWrite(t, &writeDeps{pin: true}, "shop", "UPDATE t SET a=1 \\! id", never); w.Code != http.StatusForbidden {
		t.Errorf("client command: %d", w.Code)
	}
}

func TestExploreExecuteReportsServerError(t *testing.T) {
	w, _ := execWrite(t, &writeDeps{pin: true}, "shop", "DELETE FROM nope", func(string) (string, error) {
		return "", errors.New("mariadb error: exit status 1 — output: ERROR 1146 (42S02) at line 2: Table 'shop.nope' doesn't exist\n")
	})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "ERROR 1146 (42S02) at line 2: Table 'shop.nope' doesn't exist") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
