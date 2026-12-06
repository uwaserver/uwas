package admin

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// #181: the refusal names the setting that allows resellers.
func TestUserCreateResellerRefusalNamesSetting(t *testing.T) {
	s := testServer()
	s.SetAuthManager(newMockAuthManager())
	s.config.Global.Users.AllowReseller = false
	rec := httptest.NewRecorder()
	req := withAdminContext(httptest.NewRequest("POST", "/api/v1/auth/users", strings.NewReader(
		`{"username":"newreseller","password":"Str0ng-Passw0rd!x","role":"reseller"}`)))
	req.RemoteAddr = "10.0.0.1:1234"
	s.handleUserCreateAuth(rec, req)
	if rec.Code != 400 {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Allow Resellers") || !strings.Contains(rec.Body.String(), "global.users.allow_reseller") {
		t.Fatalf("message does not name the setting: %s", rec.Body.String())
	}
}
