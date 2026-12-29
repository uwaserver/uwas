package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func softwareFollowDo(t *testing.T, s *Server, h http.HandlerFunc, method, name, body string) {
	t.Helper()
	r := httptest.NewRequest(method, "/x", strings.NewReader(body))
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	h(w, withAdminContext(r))
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", method, body, w.Code, w.Body)
	}
}

// F73610: the domain's file stayed in domains.d when its software was
// disconnected, given another domain or deleted; the next start served it again.
func TestDetachedSoftwareDomainStaysGoneAfterRestart(t *testing.T) {
	softwareInstanceForTest(t, "kuma")
	fakeSoftwareDocker(t, func(string) string { return "true" })
	s, cfg := domainFileTestServer(t, "site.example.com")
	connect := func(host string) {
		softwareFollowDo(t, s, s.handleSoftwareDomainConnect, "POST", "kuma", `{"domain":"`+host+`"}`)
	}
	expect := func(step, want string) {
		t.Helper()
		if got := domainFileTestReload(t, cfg); got != want {
			t.Errorf("%s: after a restart %s, want %s", step, got, want)
		}
	}
	connect("a.example.com")
	expect("connected", "[a.example.com site.example.com]")
	connect("b.example.com")
	expect("another domain", "[b.example.com site.example.com]")
	softwareFollowDo(t, s, s.handleSoftwareDomainDisconnect, "DELETE", "kuma", "")
	expect("disconnected", "[site.example.com]")
	connect("c.example.com")
	softwareFollowDo(t, s, s.handleSoftwareDelete, "DELETE", "kuma", "")
	expect("deleted", "[site.example.com]")
}

// F73611: a software kept the old name of a domain renamed on the Domains page:
// it could not be connected to it, and deleting it left the domain behind.
func TestSoftwareFollowsDomainRename(t *testing.T) {
	inst := softwareInstanceForTest(t, "flow")
	inst.TemplateID = "n8n"
	compose := composeN8N(softwareInstallRequest{HostPort: inst.HostPort}, softwareTemplate{WebPort: 5678})
	if err := os.WriteFile(inst.ComposeFile, []byte(compose), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveSoftwareInstance(inst); err != nil {
		t.Fatal(err)
	}
	ups := make(chan string, 8)
	fakeSoftwareDocker(t, func(call string) string {
		if strings.Contains(call, " up -d") {
			ups <- call
			return "true"
		}
		return "echo running"
	})
	s, cfg := domainFileTestServer(t, "site.example.com")
	softwareFollowDo(t, s, s.handleSoftwareDomainConnect, "POST", "flow", `{"domain":"old.example.com"}`)
	select {
	case <-ups:
	default:
		t.Fatal("control: connecting did not recreate the container")
	}

	if code := domainFileTestDo(s, http.MethodPut, "/api/v1/domains/old.example.com", `{"host":"new.example.com"}`); code != http.StatusOK {
		t.Fatalf("rename = %d", code)
	}
	got, err := loadSoftwareInstance("flow")
	if err != nil || got.Domain != "new.example.com" {
		t.Errorf("software domain = %q, %v; want new.example.com", got.Domain, err)
	}
	if data, _ := os.ReadFile(inst.ComposeFile); !strings.Contains(string(data), "https://new.example.com/") {
		t.Errorf("compose file keeps the old address:\n%s", data)
	}
	select {
	case <-ups:
	case <-time.After(5 * time.Second):
		t.Error("the running container was not recreated with the new address")
	}
	lockSoftware("flow")() // the recreation is over
	softwareFollowDo(t, s, s.handleSoftwareDelete, "DELETE", "flow", "")
	if got := domainFileTestReload(t, cfg); got != "[site.example.com]" {
		t.Errorf("after deleting the software: %s, want [site.example.com]", got)
	}
}

// F73611: one renamed by an older release still has the old name; connecting it
// to its own domain takes that over instead of answering "already exists".
func TestSoftwareConnectTakesOverItsRenamedDomain(t *testing.T) {
	inst := softwareInstanceForTest(t, "kuma")
	s, cfg := domainFileTestServer(t, "site.example.com")
	softwareFollowDo(t, s, s.handleSoftwareDomainConnect, "POST", "kuma", `{"domain":"now.example.com"}`)
	inst.Domain = "before.example.com"
	if err := saveSoftwareInstance(inst); err != nil {
		t.Fatal(err)
	}
	softwareFollowDo(t, s, s.handleSoftwareDomainConnect, "POST", "kuma", `{"domain":"now.example.com"}`)
	if got, _ := loadSoftwareInstance("kuma"); got.Domain != "now.example.com" {
		t.Errorf("software domain = %q", got.Domain)
	}
	if got := domainFileTestReload(t, cfg); got != "[now.example.com site.example.com]" {
		t.Errorf("domains = %s", got)
	}
	// A site of its own is still refused.
	r := httptest.NewRequest("POST", "/x", strings.NewReader(`{"domain":"site.example.com"}`))
	r.SetPathValue("name", "kuma")
	w := httptest.NewRecorder()
	s.handleSoftwareDomainConnect(w, withAdminContext(r))
	if w.Code != http.StatusBadRequest {
		t.Errorf("connecting to another site = %d, want 400", w.Code)
	}
}
