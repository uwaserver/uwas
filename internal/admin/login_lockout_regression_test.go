package admin

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/uwaserver/uwas/internal/auth"
)

// F73319: once an account was locked after five wrong passwords, the right one
// was also answered "invalid credentials", so its owner went on trying.
func TestLoginLockoutIsNotAWrongPassword(t *testing.T) {
	s := testServer()
	s.config.Global.Users.Enabled = true
	// Written, not created: at the real bcrypt cost the attempts take minutes
	// under the race detector.
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	users, err := json.Marshal([]auth.User{{ID: "u1", Username: "alice", Password: string(hash), Role: auth.RoleAdmin, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "users.json"), users, 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := auth.NewManager(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	s.authMgr = mgr
	login := func(pw string) (int, string) {
		rec := httptest.NewRecorder()
		s.handleLogin(rec, httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"alice","password":"`+pw+`"}`)))
		return rec.Code, rec.Body.String()
	}
	if code, body := login("correct horse battery"); code != 200 {
		t.Fatalf("control: %d %s", code, body)
	}
	if code, body := login("wrong"); code != 401 || !strings.Contains(body, "invalid credentials") {
		t.Fatalf("control: wrong password: %d %s", code, body)
	}
	t.Log("CONTROL OK")
	for range 10 {
		login("wrong")
	}
	if code, body := login("correct horse battery"); code != 429 || !strings.Contains(body, "too many failed attempts") {
		t.Errorf("EXPECTED: 429 too many failed attempts\nACTUAL: %d %s\nPROBLEM CONFIRMED", code, body)
	}
}
