//go:build unix

package database

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dbpkg "github.com/uwaserver/uwas/internal/database"
)

// auditDeps runs the real database functions and records the audit entries.
type auditDeps struct {
	readonlyTestDeps
	entries *[]string
	svcErr  error
}

func (d auditDeps) RecordAudit(_ *http.Request, action, detail string, ok bool) {
	res := "ok"
	if !ok {
		res = "failed"
	}
	*d.entries = append(*d.entries, action+" "+res+" "+detail)
}
func (d auditDeps) DropDB(n, u, h string) error { return dbpkg.DropDatabase(n, u, h) }
func (d auditDeps) CreateDB(n, u, p, h string) (*dbpkg.CreateResult, error) {
	return dbpkg.CreateDatabase(n, u, p, h)
}
func (d auditDeps) StartService() error   { return d.svcErr }
func (d auditDeps) StopService() error    { return d.svcErr }
func (d auditDeps) RestartService() error { return d.svcErr }

func do(h http.HandlerFunc, body string) (int, string) {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.SetPathValue("name", "shop")
	w := httptest.NewRecorder()
	h(w, r)
	return w.Code, w.Body.String()
}

// F73310: the Database page answered a failed create, drop, export or import
// with "database … failed" only; what the server had said was in the log.
func TestDatabaseActionsGiveTheServersReason(t *testing.T) {
	var audit []string
	h := New(auditDeps{entries: &audit})
	acts := []struct {
		name string
		call func() (int, string)
	}{
		{"create", func() (int, string) { return do(h.Create, `{"name":"shop"}`) }},
		{"drop", func() (int, string) { return do(h.Drop, "") }},
		{"export", func() (int, string) { return do(h.Export, "") }},
		{"import", func() (int, string) { return do(h.Import, "SELECT 1;") }},
	}
	fakeBin(t, map[string]string{"mariadb": "while read -r _; do :; done\n", "mariadb-dump": "echo '-- dump'\n"})
	for _, a := range acts {
		if code, body := a.call(); code != 200 {
			t.Fatalf("control: %s: %d %s", a.name, code, body)
		}
	}
	t.Log("CONTROL OK")
	const reason = "Access denied for user root"
	fail := "while read -r _; do :; done\necho 'ERROR 1698 (28000): " + reason + "' >&2\nexit 1\n"
	fakeBin(t, map[string]string{"mariadb": fail, "mariadb-dump": fail})
	for _, a := range acts {
		if code, body := a.call(); code != 500 || !strings.Contains(body, reason) {
			t.Errorf("EXPECTED: %s: 500 with %q\nACTUAL: %d %s\nPROBLEM CONFIRMED", a.name, reason, code, body)
		}
	}
}

// F73311: dropping a database, or stopping the server under every site, left
// nothing in the audit log; the same actions on a Docker database do.
func TestNativeDatabaseActionsAreAudited(t *testing.T) {
	fakeBin(t, map[string]string{"mariadb": "while read -r _; do :; done\n"})
	var audit []string
	h := New(auditDeps{entries: &audit})
	last := func() string {
		if len(audit) == 0 {
			return ""
		}
		return audit[len(audit)-1]
	}
	if do(h.Create, `{"name":"shop"}`); !strings.HasPrefix(last(), "database.create ok") {
		t.Fatalf("control: %v", audit)
	}
	t.Log("CONTROL OK")
	for want, fn := range map[string]http.HandlerFunc{
		"database.drop": h.Drop, "database.start": h.Start, "database.stop": h.Stop, "database.restart": h.Restart,
	} {
		audit = nil
		if code, body := do(fn, ""); code != 200 {
			t.Fatalf("%s: %d %s", want, code, body)
		}
		if !strings.HasPrefix(last(), want+" ok") {
			t.Errorf("EXPECTED: audit entry %q\nACTUAL: %q\nPROBLEM CONFIRMED", want, audit)
		}
	}
	h = New(auditDeps{entries: &audit, svcErr: errors.New("unit failed")})
	audit = nil
	if do(h.Stop, ""); !strings.HasPrefix(last(), "database.stop failed") {
		t.Errorf("EXPECTED: a failed stop is audited\nACTUAL: %q\nPROBLEM CONFIRMED", audit)
	}
}
