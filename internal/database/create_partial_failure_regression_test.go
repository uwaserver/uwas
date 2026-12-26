//go:build unix

package database

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeSchemaServer runs a batch statement by statement and stops at the first
// error, as the mysql client does. failOn names a statement prefix to refuse.
type fakeSchemaServer struct {
	failOn  string
	schemas map[string]bool
	users   map[string]bool
	drops   int
}

var fakeStmtRe = regexp.MustCompile("^(CREATE DATABASE|CREATE USER|GRANT|DROP DATABASE|DROP USER)[^`']*[`']([^`']+)[`']")

func (s *fakeSchemaServer) run(sql string) (string, error) {
	for _, list := range []struct {
		table string
		names map[string]bool
	}{{"SCHEMATA", s.schemas}, {"mysql.user", s.users}} {
		if strings.Contains(sql, list.table) {
			n, out := 0, ""
			for name := range list.names {
				out += name + "\n"
				if strings.Contains(sql, "'"+name+"'") {
					n++
				}
			}
			if strings.Contains(sql, "COUNT(") {
				out = fmt.Sprintln(n)
			}
			return out, nil
		}
	}
	for _, stmt := range strings.Split(sql, ";") {
		stmt = strings.TrimSpace(stmt)
		m := fakeStmtRe.FindStringSubmatch(stmt)
		if m == nil {
			continue
		}
		if s.failOn != "" && strings.HasPrefix(stmt, s.failOn) {
			return "", errors.New("ERROR 1819 (HY000) at line 3: password does not satisfy the policy")
		}
		switch m[1] {
		case "CREATE DATABASE":
			s.schemas[m[2]] = true
		case "CREATE USER":
			s.users[m[2]] = true
		case "DROP DATABASE":
			s.drops++
			delete(s.schemas, m[2])
		case "DROP USER":
			delete(s.users, m[2])
		}
	}
	return "", nil
}

// F72925: the schema was created before the account, so a refused password left
// an empty schema behind and the retry failed with "database already exists".
func TestCreateDatabaseRefusedUserLeavesNothing(t *testing.T) {
	saveHooks(t)
	srv := &fakeSchemaServer{failOn: "CREATE USER", schemas: map[string]bool{"other": true}, users: map[string]bool{}}
	runMySQLFn = srv.run
	create := func(db string) error { _, err := CreateDatabase(db, "siteuser", "weak", ""); return err }

	if err := create("site"); err == nil || !strings.Contains(err.Error(), "1819") {
		t.Fatalf("err = %v, want the server's refusal", err)
	}
	if srv.schemas["site"] || len(srv.users) != 0 {
		t.Errorf("refused creation left schemas %v, users %v", srv.schemas, srv.users)
	}
	srv.failOn = ""
	if err := create("site"); err != nil {
		t.Errorf("retry with an accepted password: %v", err)
	}
	if !srv.schemas["site"] || !srv.users["siteuser"] {
		t.Errorf("after the retry: schemas %v, users %v", srv.schemas, srv.users)
	}
	// A schema that was there before is refused and never dropped.
	if err := create("other"); !errors.Is(err, ErrDatabaseExists) || !srv.schemas["other"] || srv.drops != 0 {
		t.Errorf("existing schema: err = %v, schemas %v, drops %d", err, srv.schemas, srv.drops)
	}
}

// The same for a container; the fake docker keeps its state in files.
func TestDockerCreateDatabaseRefusedUserLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
cd '` + dir + `' || exit 9
if [ "$1" = inspect ]; then echo mariadb:11; exit 0; fi
sql=$(cat)
case "$sql" in
*SCHEMATA*"'site'"*) if [ -e schema ]; then echo 1; else echo 0; fi; exit 0;;
*mysql.user*) if [ -e user ]; then echo 1; else echo 0; fi; exit 0;;
esac
printf '%s\n' "$sql" | tr ';' '\n' | while read -r stmt; do
  case "$stmt" in
  "CREATE DATABASE"*) : > schema;;
  "CREATE USER"*) if [ -e refuse ]; then exit 1; fi; : > user;;
  "DROP "*) : > dropped;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	has := func(name string) bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }
	create := func() error { _, err := DockerDBCreateDatabase("web", "site", "siteuser", "weak"); return err }

	if err := os.WriteFile(filepath.Join(dir, "refuse"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := create(); err == nil {
		t.Fatal("refused account reported as created")
	}
	if has("schema") || has("user") {
		t.Errorf("refused creation left schema=%v user=%v", has("schema"), has("user"))
	}
	if err := os.Remove(filepath.Join(dir, "refuse")); err != nil {
		t.Fatal(err)
	}
	if err := create(); err != nil || !has("schema") || !has("user") {
		t.Errorf("retry with an accepted password: %v, schema=%v user=%v", err, has("schema"), has("user"))
	}
	if err := create(); !errors.Is(err, ErrDatabaseExists) || has("dropped") {
		t.Errorf("existing schema: err = %v, dropped=%v; want ErrDatabaseExists and no drop", err, has("dropped"))
	}
}
