package admin

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/siteuser"
)

// F73419: creating an SFTP user that failed answered "user creation failed"
// only; why was in the server log. Deleting one gives the reason.
func TestSFTPUserCreateGivesTheReason(t *testing.T) {
	orig := siteUserCreate
	t.Cleanup(func() { siteUserCreate = orig })
	root := t.TempDir()
	do := func(err error) (int, string) {
		siteUserCreate = func(webDir, host string) (*siteuser.User, string, error) {
			return &siteuser.User{Username: "uwas-a--test"}, "pw", err
		}
		s := testServer()
		s.config.Domains = []config.Domain{{Host: "a.test", Type: "static", Root: root}}
		rec := httptest.NewRecorder()
		s.handleUserCreate(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/users", strings.NewReader(`{"domain":"a.test"}`))))
		return rec.Code, rec.Body.String()
	}
	if code, body := do(siteuser.ErrInvalidInput); code != 400 || !strings.Contains(body, "invalid input") {
		t.Fatalf("control: %d %s", code, body)
	}
	t.Log("CONTROL OK")
	const reason = "ensureSFTPConfig: open /etc/ssh/sshd_config: no such file or directory"
	if code, body := do(errors.New(reason)); code != 500 || !strings.Contains(body, reason) {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED 500 with %q ACTUAL %d %s", reason, code, body)
	}
}
