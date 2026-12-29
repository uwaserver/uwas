package database

import (
	"strings"
	"testing"
)

// #162: ListDatabases fills User (and Host) from the database-level grants.
func TestListDatabasesFillsOwner(t *testing.T) {
	saveHooks(t)
	runMySQLFn = func(sql string) (string, error) {
		if strings.Contains(sql, "mysql.db") {
			return "Db\tUser\tHost\n" +
				"shop\\\\_db\tshop_user\tlocalhost\n" + // --batch escapes the backslash
				"raw\\_db\traw_user\tlocalhost\n" +
				"blog\tblog_ro\t%\n" +
				"blog\tblog_rw\t%\n", nil
		}
		return "SCHEMA_NAME\tsize_mb\ttable_count\n" +
			"blog\t1.00\t3\n" +
			"orphan\t0.00\t0\n" +
			"raw_db\t0.00\t0\n" +
			"shop_db\t2.50\t12\n", nil
	}
	dbs, err := ListDatabases()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]DBInfo{}
	for _, d := range dbs {
		got[d.Name] = d
	}
	if d := got["shop_db"]; d.User != "shop_user" || d.Host != "localhost" {
		t.Errorf("shop_db = %+v, want user shop_user@localhost", d)
	}
	if d := got["blog"]; d.User != "blog_ro, blog_rw" || d.Host != "%" {
		t.Errorf("blog = %+v, want users blog_ro, blog_rw @ %%", d)
	}
	if d := got["raw_db"]; d.User != "raw_user" {
		t.Errorf("raw_db = %+v, want raw_user", d)
	}
	if d := got["orphan"]; d.User != "" || d.Host != "localhost" {
		t.Errorf("orphan = %+v, want no user", d)
	}
}

func TestDatabaseNamesResemblingHeaders(t *testing.T) {
	saveHooks(t)
	for _, name := range []string{"SCHEMA_NAME_shop", "SCHEMA_NAME", "Db"} {
		runMySQLFn = func(sql string) (string, error) {
			switch {
			case strings.Contains(sql, "mysql.db"):
				return name + "\towner\tlocalhost\n", nil
			case strings.Contains(sql, "SUM("):
				return name + "\t1.00\t3\n", nil
			default:
				return name + "\n", nil
			}
		}
		if ok, err := DatabaseExists(name); err != nil || !ok {
			t.Errorf("DatabaseExists(%q) = %v, %v", name, ok, err)
		}
		dbs, err := ListDatabases()
		if err != nil || len(dbs) != 1 || dbs[0].Name != name || dbs[0].User != "owner" {
			t.Errorf("listing %q = %+v, %v", name, dbs, err)
		}
	}
}
