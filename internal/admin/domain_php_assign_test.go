package admin

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

type domainPHPEnv struct {
	t   *testing.T
	s   *Server
	mgr *phpmanager.Manager
	web string
}

func newDomainPHPEnv(t *testing.T) *domainPHPEnv {
	t.Helper()
	s := testServer()
	mgr := phpmanager.New(logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)
	mgr.SetInstallationsForTesting([]phpmanager.PHPInstall{
		{Version: "8.6.0", Binary: "/nonexistent/php-cgi8.6", SAPI: "cgi-fcgi"},
		{Version: "8.4.19", Binary: "/nonexistent/php-cgi8.4", SAPI: "cgi-fcgi"},
	})
	s.SetPHPManager(mgr)
	web := t.TempDir()
	s.config.Global.WebRoot = web
	return &domainPHPEnv{t: t, s: s, mgr: mgr, web: web}
}

func (e *domainPHPEnv) do(method, path, body string) {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.s.mux.ServeHTTP(rec, withAdminContext(httptest.NewRequest(method, path, strings.NewReader(body))))
	if rec.Code/100 != 2 {
		e.t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
	}
}

func (e *domainPHPEnv) add(host, typ, extra string) {
	e.t.Helper()
	e.do("POST", "/api/v1/domains", `{"host":"`+host+`","type":"`+typ+`","root":"`+e.web+"/"+host+`/public_html","ssl":{"mode":"off"}`+extra+`}`)
}

// runtimeVersion is the version of host's assignment, "" when it has none.
func (e *domainPHPEnv) runtimeVersion(host string) string {
	for _, d := range e.mgr.GetDomainInstances() {
		if d.Domain == host {
			return d.Version
		}
	}
	return ""
}

func (e *domainPHPEnv) php(host string) (addr, version string) {
	e.s.configMu.RLock()
	defer e.s.configMu.RUnlock()
	for _, d := range e.s.config.Domains {
		if d.Host == host {
			return d.PHP.FPMAddress, d.PHP.Version
		}
	}
	e.t.Fatalf("domain %s not configured", host)
	return "", ""
}

// F72500: Add stores the PHP version it assigned as php.version, so a domain
// on a worker UWAS starts (whose port names no version) comes back on it
// after a restart rather than on the first detected version.
func TestAddDomainStoresAssignedPHPVersion(t *testing.T) {
	e := newDomainPHPEnv(t)
	e.add("pick.example", "php", `,"php":{"fpm_address":"/run/php/php8.4-fpm.sock"}`)
	if got := e.runtimeVersion("pick.example"); got != "8.4.19" {
		t.Fatalf("runtime version %q, want the requested 8.4.19", got)
	}
	if _, v := e.php("pick.example"); v != "8.4.19" {
		t.Errorf("php.version %q after Add, want 8.4.19", v)
	}
}

// F72501, F72502: a type change made through Update moves the PHP worker
// with it, as Add and Delete do, instead of leaving it to the next start.
func TestUpdateDomainTypeChangeAssignsPHP(t *testing.T) {
	e := newDomainPHPEnv(t)

	e.add("up.example", "static", "")
	e.do("PUT", "/api/v1/domains/up.example", `{"type":"php"}`)
	if e.runtimeVersion("up.example") == "" {
		t.Error("static → php: no PHP worker assigned")
	}
	if addr, v := e.php("up.example"); addr == "" || v == "" {
		t.Errorf("static → php: php.fpm_address %q, php.version %q", addr, v)
	}

	e.add("down.example", "php", "")
	if e.runtimeVersion("down.example") == "" {
		t.Fatal("php Add assigned no worker")
	}
	e.do("PUT", "/api/v1/domains/down.example", `{"type":"static"}`)
	if v := e.runtimeVersion("down.example"); v != "" {
		t.Errorf("php → static: worker still assigned (%s)", v)
	}

	// An edit that keeps the type leaves the worker alone.
	e.add("same.example", "php", "")
	before := e.runtimeVersion("same.example")
	e.do("PUT", "/api/v1/domains/same.example", `{"type":"php"}`)
	if got := e.runtimeVersion("same.example"); got != before || got == "" {
		t.Errorf("php → php: worker %q, was %q", got, before)
	}
}
