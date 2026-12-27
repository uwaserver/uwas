package admin

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73163: a clone took the source's type without its upstreams or redirect
// target. The config saved with it does not load, so after a clone of a proxy
// (an app's domain) or redirect the next restart left the server down.
func TestCloneKeepsConfigLoadable(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "index.html"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newHostConflictEnv(t, []config.Domain{
		{Host: "static.test", Type: "static"},
		{Host: "app.test", Type: "proxy", Root: src, Proxy: config.ProxyConfig{Upstreams: []config.Upstream{{Address: "http://127.0.0.1:3000"}}}},
		{Host: "typeapp.test", Type: "app", Root: src},
		{Host: "moved.test", Type: "redirect", Root: src, Redirect: config.RedirectConfig{Target: "https://example.com", Status: 301}},
	})
	clone := func(source, target string) (int, string) {
		rec := httptest.NewRecorder()
		e.s.handleClone(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/clone",
			strings.NewReader(`{"source_domain":"`+source+`","target_domain":"`+target+`"}`))))
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	loads := func() error { _, err := config.Load(e.cfgPath); return err }

	if err := os.WriteFile(filepath.Join(e.s.config.Domains[0].Root, "index.html"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, body := clone("static.test", "copy.test"); code != 200 || !hasDomain(e.s, "copy.test") || loads() != nil {
		t.Fatalf("control: clone of a static site: %d %s, load: %v", code, body, loads())
	}
	t.Log("CONTROL OK")
	if code, body := clone("typeapp.test", "copy-typeapp.test"); code != 200 || loads() != nil {
		t.Fatalf("clone of an app type domain: %d %s, load: %v", code, body, loads())
	}
	for _, source := range []string{"app.test", "moved.test"} {
		target := "copy-" + source
		code, body := clone(source, target)
		err := loads()
		t.Logf("EXPECTED: refused with 400, nothing copied, config loads\nACTUAL: %d %s, load: %v", code, body, err)
		if err != nil {
			t.Fatalf("PROBLEM CONFIRMED: the saved config does not load after cloning %s", source)
		}
		if _, serr := os.Stat(filepath.Join(e.s.config.Global.WebRoot, target)); code != 400 || hasDomain(e.s, target) || serr == nil {
			t.Fatalf("clone of %s: code %d, registered %v, files copied %v", source, code, hasDomain(e.s, target), serr == nil)
		}
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
