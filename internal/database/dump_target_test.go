package database

import (
	"errors"
	"testing"
)

// #153: a dump that creates or switches to another database is refused before
// it runs, instead of filling that database while reporting success.
func TestCheckDumpTarget(t *testing.T) {
	refused := []string{
		"CREATE DATABASE IF NOT EXISTS `old_name` DEFAULT CHARACTER SET utf8mb4;\nUSE `old_name`;\nCREATE TABLE t (id int);",
		"CREATE DATABASE /*!32312 IF NOT EXISTS*/ `old_name` /*!40100 DEFAULT CHARACTER SET utf8mb4 */;",
		"-- header\nuse other;\n",
	}
	for _, sql := range refused {
		if err := CheckDumpTarget("new_db", []byte(sql)); err == nil || !errors.Is(err, ErrInvalidInput) {
			t.Errorf("CheckDumpTarget(%q) = %v, want an invalid-input refusal", sql, err)
		}
	}
	allowed := []string{
		"CREATE TABLE t (id int);\nINSERT INTO t VALUES (1);",
		"USE `new_db`;\nCREATE TABLE t (id int);",
		"INSERT INTO posts VALUES (1,'text that says use other; inline');",
	}
	for _, sql := range allowed {
		if err := CheckDumpTarget("new_db", []byte(sql)); err != nil {
			t.Errorf("CheckDumpTarget(%q) = %v, want nil", sql, err)
		}
	}
}
