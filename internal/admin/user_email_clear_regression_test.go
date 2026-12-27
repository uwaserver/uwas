package admin

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
)

// F73188: PUT /api/v1/auth/users/{name} with "email": "" answered "updated" and
// kept the address.
func TestUserEmailCanBeCleared(t *testing.T) {
	s := testServer()
	mgr, err := auth.NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	s.authMgr = mgr
	if _, err := mgr.CreateUser("bob", "bob@example.com", "correct horse battery", auth.RoleUser, nil); err != nil {
		t.Fatal(err)
	}
	put := func(body string) string {
		r := httptest.NewRequest("PUT", "/api/v1/auth/users/bob", strings.NewReader(body))
		r.SetPathValue("username", "bob")
		w := httptest.NewRecorder()
		s.handleUserUpdateAuth(w, withAdminContext(r))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		u, _ := mgr.GetUser("bob")
		return u.Email
	}
	if got := put(`{"email":"new@example.com"}`); got != "new@example.com" {
		t.Fatalf("control: %q", got)
	}
	if got := put(`{"enabled":true}`); got != "new@example.com" {
		t.Fatalf("control: a request without email changed it to %q", got)
	}
	t.Log("CONTROL OK")
	if got := put(`{"email":""}`); got != "" {
		t.Errorf("EXPECTED: no address\nACTUAL: %q\nPROBLEM CONFIRMED", got)
	}
}
