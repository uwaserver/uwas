package migrate

// Regression for F70500 / F70501. A site migration names the local schema and
// account after the REMOTE ones, often stock names ("wordpress", "wpuser")
// that another local site already uses.
//   - F70500: CREATE DATABASE IF NOT EXISTS plus a dump carrying DROP TABLE IF
//     EXISTS replaced the existing schema's tables (another site's live data).
//   - F70501: CREATE USER IF NOT EXISTS left an existing account and its
//     password in place, then GRANTed it ALL on the migrated schema; the
//     password written into wp-config was never applied.

import (
	"os/exec"
	"strings"
	"sync"
	"testing"
)

// isMigrateCountProbe reports whether a fake client call is one of
// migrateDBReal's existence probes (COUNT(*) run with -N -B -e).
func isMigrateCountProbe(args []string) bool {
	return len(args) == 6 && args[2] == "-N" && strings.HasPrefix(args[5], "SELECT COUNT(*)")
}

type existingDBServer struct {
	mu       sync.Mutex
	tables   map[string]string // schema -> table count
	users    map[string]bool
	imported []string
	granted  int
	created  int
	failSQL  bool // probes fail (client cannot reach the server)
}

func (s *existingDBServer) install(t *testing.T) {
	t.Helper()
	origExec, origLook, origTmp := execCommandFn, execLookPathFn, tempDirFn
	t.Cleanup(func() { execCommandFn, execLookPathFn, tempDirFn = origExec, origLook, origTmp })
	dir := t.TempDir()
	tempDirFn = func() string { return dir }
	execLookPathFn = func(n string) (string, error) { return "/fake/" + n, nil }
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		s.mu.Lock()
		defer s.mu.Unlock()
		joined := strings.Join(args, " ")
		switch {
		case name == "ssh" || name == "sshpass":
			return exec.Command("sh", "-c", "printf 'DROP TABLE IF EXISTS `wp_posts`;\\n'")
		case isMigrateCountProbe(args) && s.failSQL:
			return exec.Command("sh", "-c", "echo 'ERROR 2002 (HY000): Can not connect' >&2; exit 1")
		case isMigrateCountProbe(args) && strings.Contains(joined, "information_schema.tables"):
			for db, n := range s.tables {
				if strings.Contains(joined, "'"+db+"'") {
					return exec.Command("sh", "-c", "echo "+n)
				}
			}
			return exec.Command("sh", "-c", "echo 0")
		case isMigrateCountProbe(args) && strings.Contains(joined, "mysql.user"):
			for u := range s.users {
				if strings.Contains(joined, "'"+u+"'") {
					return exec.Command("sh", "-c", "echo 1")
				}
			}
			return exec.Command("sh", "-c", "echo 0")
		case strings.Contains(joined, "CREATE DATABASE"):
			s.created++
		case strings.Contains(joined, "GRANT ALL"):
			s.granted++
		case len(args) == 4 && args[0] == "--binary-mode" && args[1] == "-u" && args[2] == "root":
			s.imported = append(s.imported, args[3])
			return exec.Command("sh", "-c", "cat >/dev/null")
		}
		return exec.Command("sh", "-c", "exit 0")
	}
}

func runExistingDB(t *testing.T, s *existingDBServer, db, user string) string {
	t.Helper()
	s.install(t)
	req := MigrateRequest{SourceHost: "10.0.0.5", SourcePort: "22", SourcePath: "/var/www",
		DBName: db, DBUser: user, DBPass: "newpass", LocalRoot: t.TempDir()}
	return migrateDBReal(req, &strings.Builder{})
}

func newExistingDBServer() *existingDBServer {
	return &existingDBServer{
		tables: map[string]string{"wordpress": "12"},
		users:  map[string]bool{"wpuser": true},
	}
}

func TestMigrateDBRefusesSchemaWithTables(t *testing.T) {
	s := newExistingDBServer()
	got := runExistingDB(t, s, "wordpress", "shopuser")
	if got == "ok" || len(s.imported) != 0 || s.created != 0 || s.granted != 0 {
		t.Fatalf("existing schema with tables: result=%q imported=%v created=%d granted=%d; "+
			"want an error and no CREATE/GRANT/import", got, s.imported, s.created, s.granted)
	}
	if !strings.Contains(got, "already has tables") {
		t.Fatalf("error should name the cause, got %q", got)
	}
}

func TestMigrateDBRefusesExistingAccount(t *testing.T) {
	s := newExistingDBServer()
	got := runExistingDB(t, s, "shopdb", "wpuser")
	if got == "ok" || s.granted != 0 || len(s.imported) != 0 {
		t.Fatalf("existing account: result=%q granted=%d imported=%v; want an error and no GRANT/import",
			got, s.granted, s.imported)
	}
	if !strings.Contains(got, "already exists") {
		t.Fatalf("error should name the cause, got %q", got)
	}
}

func TestMigrateDBProbeFailureFailsClosed(t *testing.T) {
	s := newExistingDBServer()
	s.failSQL = true
	if got := runExistingDB(t, s, "shopdb", "shopuser"); got == "ok" || len(s.imported) != 0 || s.granted != 0 {
		t.Fatalf("probe failure: result=%q imported=%v granted=%d; want an error and no side effect",
			got, s.imported, s.granted)
	}
}

func TestMigrateDBEmptyExistingSchemaIsImported(t *testing.T) {
	s := newExistingDBServer()
	s.tables["emptydb"] = "0"
	if got := runExistingDB(t, s, "emptydb", "shopuser"); got != "ok" || len(s.imported) != 1 || s.granted != 1 {
		t.Fatalf("empty schema + fresh account: result=%q imported=%v granted=%d; want ok, one import, one grant",
			got, s.imported, s.granted)
	}
}

func TestMigrateDBFreshSchemaAndAccountImported(t *testing.T) {
	s := newExistingDBServer()
	if got := runExistingDB(t, s, "shopdb", "shopuser"); got != "ok" || len(s.imported) != 1 || s.imported[0] != "shopdb" {
		t.Fatalf("fresh schema/account: result=%q imported=%v; want ok and import into shopdb", got, s.imported)
	}
}
