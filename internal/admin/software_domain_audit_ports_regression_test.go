package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/config"
)

// F73571: a refused or failed domain change of a software left no audit entry.
func TestFailedSoftwareDomainChangeIsAudited(t *testing.T) {
	oldRoot := softwareLibraryRoot
	softwareLibraryRoot = t.TempDir()
	t.Cleanup(func() { softwareLibraryRoot = oldRoot })
	s := testServerFromConfig(t, &config.Config{Domains: []config.Domain{{Host: "taken.example.com", Type: "static"}}})
	dir := filepath.Join(softwareLibraryRoot, "flow")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	inst := softwareInstance{Name: "flow", TemplateID: "n8n", Dir: dir, HasWeb: true, HostPort: 5678,
		Domain: "flow.example.com", ComposeFile: filepath.Join(dir, "missing.yml")}
	if err := saveSoftwareInstance(inst); err != nil {
		t.Fatal(err)
	}
	do := func(h http.HandlerFunc, body string) AuditEntry {
		t.Helper()
		before := len(s.auditBuf.Snapshot())
		r := httptest.NewRequest("POST", "/x", strings.NewReader(body))
		r.SetPathValue("name", "flow")
		w := httptest.NewRecorder()
		h(w, withAdminContext(r))
		if w.Code < 400 {
			t.Fatalf("control: %d %s, want a failure", w.Code, w.Body)
		}
		got := s.auditBuf.Snapshot()
		if len(got) != before+1 {
			t.Errorf("%s: %d new audit entries, want 1", body, len(got)-before)
			return AuditEntry{}
		}
		return got[len(got)-1]
	}
	for body, h := range map[string]http.HandlerFunc{
		`{"domain":"taken.example.com"}`: s.handleSoftwareDomainConnect,    // belongs to a site
		`{"domain":"new.example.com"}`:   s.handleSoftwareDomainConnect,    // compose file gone
		``:                               s.handleSoftwareDomainDisconnect, // same
	} {
		if e := do(h, body); e.Success || !strings.HasPrefix(e.Action, "software.domain.") {
			t.Errorf("%s: audit entry %+v", body, e)
		}
	}
}

// F73576: the additional ports of a stopped app were offered to new software,
// and the app could not start afterwards.
func TestSoftwarePortCheckKnowsAdditionalAppPorts(t *testing.T) {
	oldRoot, oldFree := softwareLibraryRoot, softwarePortAvailable
	softwareLibraryRoot, softwarePortAvailable = t.TempDir(), func(int) bool { return true }
	t.Cleanup(func() { softwareLibraryRoot, softwarePortAvailable = oldRoot, oldFree })
	s := testServer()
	mgr := apps.NewManager(apps.NewStore(filepath.Join(t.TempDir(), "apps.d")), nil)
	if err := mgr.Register(&apps.App{Name: "multi", Runtime: apps.RuntimeCustom, Command: "sleep 1", Port: 45410, Ports: []int{45411}, WorkDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	s.SetAppsManager(mgr)
	for port, free := range map[int]bool{45410: false, 45411: false, 45412: true} {
		if reason := s.softwarePortUnavailableReason(port); (reason == "") != free {
			t.Errorf("port %d: reason %q, want free=%v", port, reason, free)
		}
	}
}

// F73575: a site changed from an app proxy to static files kept its upstreams
// and was reported down once the app was stopped. F73572: apps:// in any case.
func TestDomainHealthOfFormerAppProxy(t *testing.T) {
	s := testServer()
	mgr := apps.NewManager(apps.NewStore(filepath.Join(t.TempDir(), "apps.d")), nil)
	if err := mgr.Register(&apps.App{Name: "demo", Runtime: apps.RuntimeCustom, Command: "sleep 30", Port: 45420, WorkDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.StopAll)
	s.SetAppsManager(mgr)
	d := config.Domain{Host: "a.test", Type: "proxy", Proxy: config.ProxyConfig{Upstreams: []config.Upstream{{Address: "APPS://demo"}}}}
	if _, errText, _ := s.domainHealthURL(d); errText == "" {
		t.Error("control: a proxy to a stopped app must be down")
	}
	d.Type = "static"
	if url, errText, _ := s.domainHealthURL(d); url != "http://a.test/" || errText != "" {
		t.Errorf("static site: checked at %q, error %q", url, errText)
	}
	d.Type = "proxy"
	if err := mgr.Start("demo"); err != nil {
		t.Fatal(err)
	}
	if url, errText, _ := s.domainHealthURL(d); url != "http://127.0.0.1:45420/" {
		t.Errorf("proxy: checked at %q, error %q", url, errText)
	}
}
