package php

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/phpmanager"
)

func assignPHP(h *Handler, version string) (int, map[string]any) {
	rec := httptest.NewRecorder()
	h.DomainAssign(rec, httptest.NewRequest("POST", "/api/v1/php/domains", strings.NewReader(`{"domain":"v.example","version":"`+version+`"}`)))
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

// F73752: assigning or changing the PHP version answered as if all was well
// when the worker did not start; only the server log had the reason.
func TestAssignReportsWorkerThatDidNotStart(t *testing.T) {
	h, _, mgr := newVersionSite(t)
	installs := mgr.Installations()
	mgr.SetInstallationsForTesting(append(installs, phpmanager.PHPInstall{Version: "8.5.0", Binary: "/nonexistent/php", SAPI: "cli"}))
	mgr.UnassignDomain("v.example")
	code, body := assignPHP(h, "8.6.1")
	if code != http.StatusCreated || body["start_error"] != nil || body["domain"] != "v.example" {
		t.Fatalf("control: assign = %d %v", code, body)
	}
	// Assigning started it: a client must not start it again (F73768).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/php/domains/v.example/start", nil)
	req.SetPathValue("domain", "v.example")
	h.DomainStart(rec, req)
	if !strings.Contains(rec.Body.String(), "already running") {
		t.Fatalf("control: start after assign = %d %s", rec.Code, rec.Body)
	}
	t.Log("CONTROL OK")

	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/v1/php/domains/v.example/version", strings.NewReader(`{"version":"8.5.0"}`))
	req.SetPathValue("domain", "v.example")
	h.DomainChangeVersion(rec, req)
	var changed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &changed)
	mgr.UnassignDomain("v.example")
	code, body = assignPHP(h, "8.5.0")
	t.Logf("EXPECTED: both answers carry start_error\nACTUAL: change=%d %v, assign=%d %v", rec.Code, changed["start_error"], code, body["start_error"])
	if changed["start_error"] == nil || body["start_error"] == nil {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73766: an assignment whose config could not be saved was reported as failed
// but stayed in effect, so trying again answered "already has a PHP assignment".
func TestFailedAssignCanBeRetried(t *testing.T) {
	h, d, mgr := newVersionSite(t)
	mgr.UnassignDomain("v.example")
	d.version, d.addr = "", "10.0.0.5:9000"
	h.deps = &failPersistOnce{siteDeps: d}
	if code, _ := assignPHP(h, "8.6.1"); code != http.StatusInternalServerError {
		t.Fatalf("control: assign with an unwritable config = %d, want 500", code)
	}
	t.Log("CONTROL OK")
	d.mu.Lock()
	version, addr := d.version, d.addr
	d.mu.Unlock()
	left := len(mgr.GetDomainInstances())
	code, body := assignPHP(h, "8.6.1")
	t.Logf("EXPECTED: nothing assigned, config unchanged (version \"\", 10.0.0.5:9000), retry 201\nACTUAL: assigned=%d version=%q address=%s retry=%d %v",
		left, version, addr, code, body["error"])
	if left != 0 || version != "" || addr != "10.0.0.5:9000" || code != http.StatusCreated {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

func (d *siteDeps) DomainFPMAddress(string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.addr
}
