package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
	"golang.org/x/crypto/bcrypt"
)

// F73783 (found as F72969): the role "user" is documented as read-only, but 22
// routes changed its own site: files, PHP, WordPress, the SFTP account.
func TestUserRoleIsReadOnly(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "www", "own.example", "public_html")
	adir := filepath.Join(dir, "auth")
	for _, d := range []string{root, adir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &config.Config{Global: config.GlobalConfig{WebRoot: filepath.Join(dir, "www")},
		Domains: []config.Domain{{Host: "own.example", Type: "static", Root: root, SSL: config.SSLConfig{Mode: "off"}}}}
	cfg.Global.Admin.APIKey = "adminkey-0123456789"
	cfg.Global.Users.Enabled = true
	s := testServerFromConfig(t, cfg)
	hash, err := bcrypt.GenerateFromPassword([]byte("pw-correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	var users []*auth.User
	for _, r := range []auth.Role{auth.RoleUser, auth.RoleReseller, auth.RoleAdmin} {
		users = append(users, &auth.User{ID: string(r), Username: string(r), Password: string(hash), Role: r, Enabled: true, Domains: []string{"own.example"}})
	}
	data, err := json.Marshal(users)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adir, "users.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := auth.NewManager(adir, cfg.Global.Admin.APIKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	s.SetAuthManager(mgr)

	token := map[string]string{}
	for _, u := range users {
		sess, err := mgr.Authenticate(u.Username, "pw-correct-horse")
		if err != nil {
			t.Fatal(err)
		}
		token[u.Username] = sess.Token
	}
	do := func(h http.Handler, who, method, path, body string) int {
		req := httptest.NewRequest(method, "http://admin.local"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		if who != "" {
			req.Header.Set("X-Session-Token", token[who])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// The effect, through the real handlers.
	real := s.authMiddleware(requireJSONMiddleware(s.mux.(*testMux).mux))
	write := func(who string) (int, bool) {
		code := do(real, who, "PUT", "/api/v1/files/own.example/write", `{"path":"`+who+`.txt","content":"x"}`)
		_, err := os.Stat(filepath.Join(root, who+".txt"))
		return code, err == nil
	}
	if code, made := write("reseller"); code != 200 || !made {
		t.Fatalf("control: a reseller's write: %d, file %v", code, made)
	}
	if code, made := write("user"); code != 403 || made {
		t.Errorf("a user's write: %d, file %v; want 403 and no file", code, made)
	}
	if code := do(real, "user", "GET", "/api/v1/files/own.example/list", ""); code != 200 {
		t.Errorf("a user's file list: %d, want 200", code)
	}

	// Every route, with a stand-in for the handlers so none of them runs.
	reached := s.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(299) }))
	routes := surfaceParseRoutes(t)
	if len(routes) < 200 {
		t.Fatalf("only %d routes found", len(routes))
	}
	for _, r := range routes {
		path := strings.NewReplacer("{domain}", "own.example", "{host}", "own.example").Replace(r.pattern)
		want := 299
		// Their own login, password and API key stay theirs to change; a deploy
		// webhook has a secret of its own instead of a user.
		if r.method != "GET" && !strings.HasPrefix(path, "/api/v1/auth/") && !strings.HasSuffix(path, "/webhook") {
			want = 403
		}
		if got := do(reached, "user", r.method, path, ""); got != want {
			t.Errorf("user %s %s: %d, want %d", r.method, r.pattern, got, want)
		}
		for _, who := range []string{"reseller", "admin"} {
			if got := do(reached, who, r.method, path, ""); got != 299 {
				t.Errorf("%s %s %s: %d, want 299", who, r.method, r.pattern, got)
			}
		}
	}
	if got := do(reached, "", "POST", "/api/v1/auth/login", ""); got != 299 {
		t.Errorf("login: %d", got)
	}
}
