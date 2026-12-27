package admin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/siteuser"
)

// hashedSFTPAccount is the documented name of an account whose host does not
// fit: 23 characters of the packed host, "-" and 8 hex digits of its hash.
func hashedSFTPAccount(host string) string {
	sum := sha256.Sum256([]byte(host))
	return ("uwas-" + strings.ReplaceAll(host, ".", "--"))[:23] + "-" + hex.EncodeToString(sum[:4])
}

// F73250: an account with a hashed name whose home is not named after the host
// (every app with "_" or a longer name, a domain with a root of its own) was
// listed under a made-up domain. The panel deletes and edits keys by that
// domain: "deleted" was answered while the account kept working.
func TestSFTPUserListNamesTheRealTarget(t *testing.T) {
	const long = "customer-portal.shop.example.com"
	s := testServer()
	s.config.Domains = []config.Domain{{Host: long, Type: "static", Root: "/srv/sites/portal"}, {Host: "a.example"}}
	accounts := map[string]string{
		"uwas-a--example":       "a.example",
		hashedSFTPAccount(long): long,
	}
	appTarget := "app-node--u--worker.uwas.local"
	accounts[hashedSFTPAccount(appTarget)] = appTarget
	old := siteUserList
	t.Cleanup(func() { siteUserList = old })
	siteUserList = func() (out []siteuser.User) {
		for name := range accounts {
			// What ListUsers makes of a name it cannot match to the home.
			out = append(out, siteuser.User{Username: name, HomeDir: "/srv/sites",
				Domain: strings.ReplaceAll(strings.TrimPrefix(name, "uwas-"), "--", ".")})
		}
		return out
	}
	mgr := apps.NewManager(apps.NewStore(filepath.Join(t.TempDir(), "apps.d")), nil)
	if err := mgr.Register(&apps.App{Name: "node_worker", Runtime: apps.RuntimeNode, WorkDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	s.SetAppsManager(mgr)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/users", nil))
	var body struct{ Items []siteuser.User }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Items) != 3 {
		t.Fatalf("list: %v %s", err, rec.Body)
	}
	for _, u := range body.Items {
		want := accounts[u.Username]
		if want == "a.example" {
			if u.Domain != want {
				t.Fatalf("control: %q", u.Domain)
			}
			t.Log("CONTROL OK")
			continue
		}
		if u.Domain != want {
			t.Errorf("EXPECTED: %s\nACTUAL: %s\nPROBLEM CONFIRMED", want, u.Domain)
		}
	}
}

// F73252: the credentials shown for a new account always said port 22, also
// where sshd listens elsewhere.
func TestSFTPUserCreateReportsSSHPort(t *testing.T) {
	oldCreate, oldFile := siteUserCreate, sshdConfigFile
	t.Cleanup(func() { siteUserCreate, sshdConfigFile = oldCreate, oldFile })
	siteUserCreate = func(webDir, host string) (*siteuser.User, string, error) {
		return &siteuser.User{Username: "u", Domain: host, WebDir: webDir}, "pw", nil
	}
	fakeExternalHost(t, "api.ipify.org:443", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("203.0.113.10"))
	}))
	s := testServer()
	s.config.Domains = []config.Domain{{Host: "a.example", Type: "static", Root: t.TempDir()}}
	for _, c := range []struct{ conf, want string }{
		{"", "22"}, {"Port 22\nPort 2222\n", "22"}, {"Port 2222\n", "2222"},
	} {
		sshdConfigFile = filepath.Join(t.TempDir(), "sshd_config")
		if err := os.WriteFile(sshdConfigFile, []byte(c.conf), 0o600); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/users", strings.NewReader(`{"domain":"a.example"}`)))
		var got map[string]string
		json.Unmarshal(rec.Body.Bytes(), &got)
		if got["port"] != c.want {
			t.Errorf("sshd_config %q\nEXPECTED: %s\nACTUAL: %s (%d %s)\nPROBLEM CONFIRMED", c.conf, c.want, got["port"], rec.Code, rec.Body)
		} else {
			t.Logf("OK %q -> %s", c.conf, c.want)
		}
	}
}
