package admin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
)

// F73155: multi-user auth switched on from Settings builds its manager without
// the audit callback the server start sets, so failed logins left no trace in
// the audit log until the next restart.
func TestFailedLoginAuditedWhenMultiUserEnabledAtRuntime(t *testing.T) {
	dir := t.TempDir()
	seedAuthUsers(t, dir, nil, "alice")
	s := testServerFromConfig(t, &config.Config{Global: config.GlobalConfig{WebRoot: dir}})
	s.ensureAuthManagerFromConfig()
	if s.getAuthMgr() != nil {
		t.Fatal("control: manager exists while multi-user is off")
	}
	s.config.Global.Users.Enabled = true
	s.ensureAuthManagerFromConfig()
	mgr, ok := s.getAuthMgr().(*auth.Manager)
	if !ok {
		t.Fatal("control: no manager after enabling multi-user")
	}
	t.Cleanup(mgr.Stop)
	if code, p := postLogin(s, "alice", "correct horse battery"); code != http.StatusOK || len(failedLoginIPs(s)) != 0 {
		t.Fatalf("control: login = %d %s, failed entries %d", code, p, len(failedLoginIPs(s)))
	}
	t.Log("CONTROL OK")
	for i, user := range []string{"alice", "nobody"} { // wrong password, unknown user
		if code, p := postLogin(s, user, "guess"); code != http.StatusUnauthorized {
			t.Fatalf("%s: %d %s", user, code, p)
		}
		got := len(failedLoginIPs(s))
		t.Logf("%s: EXPECTED failed-login entries: %d ACTUAL: %d", user, i+1, got)
		if got != i+1 {
			t.Errorf("%s: failed-login entries = %d, want %d", user, got, i+1)
		}
	}
}

// F73156: bcrypt refuses passwords over 72 bytes. Changing your own password
// to one answered 401, which the dashboard takes for an expired session: it
// logged the user out instead of saying what was wrong.
func TestOverlongNewPasswordIsABadRequest(t *testing.T) {
	dir := t.TempDir()
	seedAuthUsers(t, dir, nil, "alice")
	mgr, err := auth.NewManager(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	s := testServer()
	s.SetAuthManager(mgr)
	alice, _ := mgr.GetUser("alice")
	current := "correct horse battery"
	change := func(cur, next string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/users/alice/password",
			strings.NewReader(fmt.Sprintf(`{"current_password":%q,"new_password":%q}`, cur, next)))
		r.SetPathValue("username", "alice")
		r = r.WithContext(auth.WithUser(r.Context(), alice))
		rec := httptest.NewRecorder()
		s.handleUserChangePasswordAuth(rec, r)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	max := strings.Repeat("a", 72)
	if code, body := change("wrong", max); code != http.StatusUnauthorized {
		t.Fatalf("control: wrong current password = %d %s", code, body)
	}
	if code, body := change(current, max); code != http.StatusOK {
		t.Fatalf("control: 72 bytes = %d %s", code, body)
	}
	t.Log("CONTROL OK")
	for _, next := range []string{strings.Repeat("b", 73), strings.Repeat("ş", 40)} { // 73 and 80 bytes
		code, body := change(max, next)
		t.Logf("%d bytes: EXPECTED: 400 ACTUAL: %d %s", len(next), code, body)
		if code != http.StatusBadRequest || !strings.Contains(body, "72") {
			t.Errorf("%d bytes: %d %s, want 400 naming the limit", len(next), code, body)
		}
	}
	if err := mgr.VerifyPassword("alice", max); err != nil {
		t.Errorf("a refused change altered the password: %v", err)
	}
}
