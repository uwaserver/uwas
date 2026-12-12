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
		// F72300: another database on a case-sensitive server.
		"CREATE DATABASE IF NOT EXISTS `New_DB`;\nUSE `New_DB`;",
		// F72301: quoted names outside [A-Za-z0-9_$-] were skipped or cut.
		"CREATE DATABASE `şirket` /*!40100 DEFAULT CHARACTER SET utf8mb4 */;\nUSE `şirket`;",
		"USE `new_db copy`;",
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
