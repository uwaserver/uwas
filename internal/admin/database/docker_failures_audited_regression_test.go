//go:build unix

package database

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// F73418: the audit log is documented to hold all admin actions, but a Docker
// database action that failed was not in it, also not a dump whose import
// stopped half-way.
func TestDockerDatabaseFailuresAreAudited(t *testing.T) {
	for _, tc := range []struct {
		action, body string
		h            func(*Handler) http.HandlerFunc
	}{
		{"docker_db.create_database", `{"name":"shop"}`, func(h *Handler) http.HandlerFunc { return h.DockerCreateDatabase }},
		{"docker_db.drop_database", "", func(h *Handler) http.HandlerFunc { return h.DockerDropDatabase }},
		{"docker_db.import", "SELECT 1;", func(h *Handler) http.HandlerFunc { return h.DockerImport }},
		{"docker_db.remove", "", func(h *Handler) http.HandlerFunc { return h.DockerRemove }},
		{"docker_db.create", `{"engine":"mariadb","name":"x","port":33999,"root_pass":"pw"}`, func(h *Handler) http.HandlerFunc { return h.DockerCreate }},
	} {
		for _, fails := range []bool{false, true} {
			end := "exit 0\n"
			if fails {
				end = "echo boom >&2; exit 1\n"
			}
			fakeBin(t, map[string]string{"docker": `case "$1" in
version|info) echo 27.0; exit 0;;
ps) exit 0;;
inspect) echo mariadb:11; exit 0;;
exec) sql=$(while read -r l; do echo "$l"; done); case "$sql" in *information_schema*|*mysql.user*) echo 0; exit 0;; esac;;
esac
` + end})
			var audit []string
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			req.SetPathValue("name", "uwas-db-x")
			req.SetPathValue("db", "shop")
			rec := httptest.NewRecorder()
			tc.h(New(auditDeps{entries: &audit}))(rec, req)
			has := func(res string) bool {
				return slices.ContainsFunc(audit, func(e string) bool { return strings.HasPrefix(e, tc.action+" "+res+" ") })
			}
			if !fails {
				if rec.Code >= 300 || !has("ok") {
					t.Fatalf("control: %s: %d %s %q", tc.action, rec.Code, rec.Body, audit)
				}
				t.Log("CONTROL OK")
			} else if rec.Code != 500 || has("ok") {
				t.Fatalf("%s: %d %s %q", tc.action, rec.Code, rec.Body, audit)
			} else if !has("failed") || len(audit) != 1 {
				t.Errorf("PROBLEM CONFIRMED: %s failed: EXPECTED one failed audit entry ACTUAL %q", tc.action, audit)
			}
		}
	}
}
