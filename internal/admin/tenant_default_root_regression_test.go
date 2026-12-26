package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
	"golang.org/x/crypto/bcrypt"
)

// F72973: a hostname nobody has configured gets <web_root>/<host>/public_html.
// When that directory is the docroot of another customer's site (the site was
// renamed, or an admin placed it there), a customer assigned the free hostname
// read and wrote that site's files, and could create a site serving them.
func TestDefaultRootOfAnotherTenantIsRefused(t *testing.T) {
	dir := t.TempDir()
	webRoot := filepath.Join(dir, "www")
	victimRoot := filepath.Join(webRoot, "old.example", "public_html")
	if err := os.MkdirAll(victimRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(victimRoot, "secret.txt")
	if err := os.WriteFile(secret, []byte("victim"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Global: config.GlobalConfig{WebRoot: webRoot, LogLevel: "info", LogFormat: "text"},
		Domains: []config.Domain{{Host: "new.example", Type: "static", Root: victimRoot, SSL: config.SSLConfig{Mode: "off"}}}}
	cfg.Global.Admin.APIKey = "adminkey-0123456789"
	cfg.Global.Users.Enabled = true
	s := testServerFromConfig(t, cfg)
	s.configPath = filepath.Join(dir, "uwas.yaml")
	hash, _ := bcrypt.GenerateFromPassword([]byte("pw-correct-horse"), bcrypt.MinCost)
	mk := func(id, name string, role auth.Role, domains ...string) *auth.User {
		return &auth.User{ID: id, Username: name, Password: string(hash), Role: role, Enabled: true, Domains: domains, CreatedAt: time.Now()}
	}
	adir := filepath.Join(dir, "auth")
	_ = os.MkdirAll(adir, 0o755)
	data, _ := json.Marshal([]*auth.User{
		mk("1", "owner", auth.RoleReseller, "new.example", "old.example"),
		mk("2", "other", auth.RoleReseller, "old.example", "free.example"),
	})
	_ = os.WriteFile(filepath.Join(adir, "users.json"), data, 0o600)
	mgr, err := auth.NewManager(adir, cfg.Global.Admin.APIKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	s.SetAuthManager(mgr)
	h := s.authMiddleware(requireJSONMiddleware(s.mux.(*testMux).mux))
	do := func(who, method, path, body string) *httptest.ResponseRecorder {
		sess, err := mgr.Authenticate(who, "pw-correct-horse")
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "http://admin.local"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("X-Session-Token", sess.Token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Unaffected: the owner reaches its files, and a hostname whose default
	// directory is free works for its customer before and after the site exists.
	if rec := do("owner", "GET", "/api/v1/files/new.example/read?path=secret.txt", ""); rec.Code != http.StatusOK {
		t.Fatalf("control: owner read = %d %s", rec.Code, rec.Body)
	}
	if rec := do("owner", "GET", "/api/v1/files/old.example/read?path=secret.txt", ""); rec.Code != http.StatusOK {
		t.Fatalf("control: owner by the old name = %d %s", rec.Code, rec.Body)
	}
	if rec := do("other", "GET", "/api/v1/files/free.example/list", ""); rec.Code != http.StatusOK {
		t.Fatalf("control: free hostname list = %d %s", rec.Code, rec.Body)
	}
	if rec := do("other", "POST", "/api/v1/domains", `{"host":"free.example","type":"static","ssl":{"mode":"off"}}`); rec.Code != http.StatusCreated {
		t.Fatalf("control: free hostname add = %d %s", rec.Code, rec.Body)
	}
	t.Log("CONTROL OK")

	read := do("other", "GET", "/api/v1/files/old.example/read?path=secret.txt", "")
	do("other", "PUT", "/api/v1/files/old.example/write", `{"path":"secret.txt","content":"defaced"}`)
	keys := do("other", "GET", "/api/v1/users/old.example/ssh-keys", "")
	wp := do("other", "POST", "/api/v1/wordpress/install", `{"domain":"old.example","db_name":"x"}`)
	add := do("other", "POST", "/api/v1/domains", `{"host":"old.example","type":"static","ssl":{"mode":"off"}}`)
	content, _ := os.ReadFile(secret)
	t.Logf("EXPECTED: 403 for each, file still \"victim\"\nACTUAL: read=%d ssh-keys=%d wordpress=%d add=%d file=%q",
		read.Code, keys.Code, wp.Code, add.Code, content)
	if read.Code != 403 || keys.Code != 403 || wp.Code != 403 || add.Code != 403 || string(content) != "victim" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// Edge cases of F72973: which layouts count as another site's directory.
func TestDefaultRootOwnerLayouts(t *testing.T) {
	web := t.TempDir()
	def := filepath.Join(web, "free.example", "public_html")
	if err := os.MkdirAll(filepath.Join(def, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(web, "link")
	if err := os.Symlink(def, link); err != nil {
		t.Skip("no symlinks")
	}
	for _, c := range []struct {
		name, root, want string
	}{
		{"same", def, "victim.example"},
		{"inside it", filepath.Join(def, "app"), "victim.example"},
		{"around it", filepath.Dir(def), "victim.example"},
		{"by symlink", link, "victim.example"},
		{"sibling", filepath.Join(web, "victim.example", "public_html"), ""},
		{"web root itself", web, ""},
		{"no root", "", ""},
	} {
		cfg := &config.Config{Global: config.GlobalConfig{WebRoot: web, LogLevel: "error", LogFormat: "text"},
			Domains: []config.Domain{{Host: "victim.example", Type: "static", Root: c.root}}}
		s := testServerFromConfig(t, cfg)
		mgr, err := auth.NewManager(t.TempDir(), "adminkey-0123456789")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(mgr.Stop)
		s.SetAuthManager(mgr)
		as := func(u *auth.User) *http.Request {
			r := httptest.NewRequest("GET", "/", nil)
			return r.WithContext(auth.WithUser(r.Context(), u))
		}
		if got := s.defaultRootOwner(as(&auth.User{Role: auth.RoleReseller, Domains: []string{"free.example"}}), "free.example"); got != c.want {
			t.Errorf("%s: owner = %q, want %q", c.name, got, c.want)
		}
		if got := s.defaultRootOwner(as(&auth.User{Role: auth.RoleAdmin}), "free.example"); got != "" {
			t.Errorf("%s: admin refused because of %q", c.name, got)
		}
	}
}
