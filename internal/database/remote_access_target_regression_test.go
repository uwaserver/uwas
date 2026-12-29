package database

import (
	"errors"
	"strings"
	"testing"
)

// F73686: remote access to a database that does not exist was granted all the
// same; whatever database got that name later was open to the account.
func TestRemoteAccessNeedsAnExistingDatabase(t *testing.T) {
	writes, sqls := remoteAccessHooks(t, func(string) (string, error) { return "0\n", nil })
	if _, err := ConfigureRemoteAccess("fresh", "%", "pw", "appdb"); err != nil {
		t.Fatalf("control: %v", err)
	}
	*writes, *sqls = nil, nil
	_, err := ConfigureRemoteAccess("fresh", "%", "pw", "typo")
	if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "typo") {
		t.Errorf("err = %v, want a refusal that names the database", err)
	}
	if strings.Contains(strings.Join(*sqls, "\n"), "CREATE USER") || len(*writes) != 0 {
		t.Errorf("account or config changed: %q %q", *sqls, *writes)
	}
}

// F73687: MySQL 8's own accounts were listed as the operator's users.
func TestListUsersLeavesOutSystemAccounts(t *testing.T) {
	saveHooks(t)
	runMySQLFn = func(string) (string, error) {
		return "mysql.infoschema\tlocalhost\nmysql.session\tlocalhost\nmysql.sys\tlocalhost\nshop\tlocalhost\n", nil
	}
	users, err := ListUsers()
	if err != nil || len(users) != 1 || users[0].User != "shop" {
		t.Errorf("users = %v, %v; want shop alone", users, err)
	}
}
