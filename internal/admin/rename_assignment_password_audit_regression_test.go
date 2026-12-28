package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
)

// adAuthEnv has the resellers rita and bob, stored with cheap password hashes.
func adAuthEnv(t *testing.T) (*Server, *auth.Manager, string) {
	t.Helper()
	web := t.TempDir()
	root := filepath.Join(web, "old.test", "public_html")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	s := testServerFromConfig(t, &config.Config{
		Global:  config.GlobalConfig{WebRoot: web, Users: config.UsersConfig{Enabled: true}},
		Domains: []config.Domain{{Host: "old.test", Type: "static", Root: root, SSL: config.SSLConfig{Mode: "off"}}},
	})
	dir := t.TempDir()
	hash, err := bcrypt.GenerateFromPassword([]byte("S3cure-Passw0rd!"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	users, err := json.Marshal([]*auth.User{
		{ID: "u1", Username: "rita", Password: string(hash), Role: auth.RoleReseller, Enabled: true, Domains: []string{"other.test", "OLD.test"}},
		{ID: "u2", Username: "bob", Password: string(hash), Role: auth.RoleReseller, Enabled: true, Domains: []string{"other.test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(adUsersFile(dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adUsersFile(dir), users, 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := auth.NewManager(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	s.SetAuthManager(mgr)
	return s, mgr, dir
}

// F73505: a site renamed by an admin stayed assigned to its reseller under the
// old name, so the reseller lost the site.
func TestAdminRenameKeepsResellerAssignment(t *testing.T) {
	s, mgr, _ := adAuthEnv(t)
	sess, err := mgr.Authenticate("rita", "S3cure-Passw0rd!") // logged in before the rename
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPut, "/api/v1/domains/old.test", strings.NewReader(`{"host":"new.test"}`))
	r.SetPathValue("host", "old.test")
	w := httptest.NewRecorder()
	s.handleUpdateDomain(w, withAdminContext(r))
	if w.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	rita, _ := mgr.GetUser("rita")
	if !mgr.CanManageDomain(rita, "new.test") || mgr.CanManageDomain(rita, "old.test") || !mgr.CanManageDomain(rita, "other.test") {
		t.Errorf("rita's domains after the rename: %v, want [other.test new.test]", rita.Domains)
	}
	r = httptest.NewRequest(http.MethodGet, "/api/v1/domains/new.test", nil)
	r.Header.Set("X-Session-Token", sess.Token)
	w = httptest.NewRecorder()
	s.authMiddleware(s.mux).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Errorf("rita opens the renamed site in the same session: %d %s", w.Code, w.Body)
	}
	if bob, _ := mgr.GetUser("bob"); !slices.Equal(bob.Domains, []string{"other.test"}) {
		t.Errorf("bob's domains changed: %v", bob.Domains)
	}
}

func adChangePassword(s *Server, u *auth.User, current string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"current_password":"`+current+`","new_password":"An0ther-Passw0rd!"}`))
	r.SetPathValue("username", u.Username)
	w := httptest.NewRecorder()
	s.handleUserChangePasswordAuth(w, r.WithContext(auth.WithUser(r.Context(), u)))
	return w
}

func adPasswordAudit(s *Server) (out []AuditEntry) {
	for _, e := range s.auditBuf.Snapshot() {
		if e.Action == "auth.user.password" {
			out = append(out, e)
		}
	}
	return out
}

// F73506: a wrong current password on a password change left no audit entry
// (the same guess on the API key route does), and a password that was changed
// but could not be stored was answered 401 with nothing in the audit log.
func TestPasswordChangeFailuresAreAudited(t *testing.T) {
	s, mgr, dir := adAuthEnv(t)
	u, ok := mgr.GetUser("rita")
	if !ok {
		t.Fatal("rita not loaded")
	}
	if w := adChangePassword(s, u, "guess"); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", w.Code)
	}
	if got := adPasswordAudit(s); len(got) != 1 || got[0].Success {
		t.Errorf("audit after a wrong current password: %+v, want one failure", got)
	}
	// users.json cannot be written.
	if err := os.Mkdir(adUsersFile(dir)+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}
	before := len(adPasswordAudit(s))
	w := adChangePassword(s, u, "S3cure-Passw0rd!")
	if w.Code != http.StatusInternalServerError {
		t.Errorf("unstored change: status %d %s, want 500", w.Code, w.Body)
	}
	if got := adPasswordAudit(s); len(got) != before+1 || got[len(got)-1].Success {
		t.Errorf("audit after an unstored change: %+v", got)
	}
}

func adUsersFile(dir string) string { return filepath.Join(dir, "users.json") }
