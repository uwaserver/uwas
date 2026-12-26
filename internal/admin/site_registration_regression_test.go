package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/migrate"
	"github.com/uwaserver/uwas/internal/phpmanager"
	uwastls "github.com/uwaserver/uwas/internal/tls"
)

// phpSiteEnv is a server with source.test on a PHP worker of its own.
func phpSiteEnv(t *testing.T) (*hostConflictEnv, *phpmanager.Manager, string) {
	t.Helper()
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep binary")
	}
	worker := filepath.Join(t.TempDir(), "php-cgi")
	if err := os.WriteFile(worker, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := phpmanager.New(logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)
	mgr.SetInstallationsForTesting([]phpmanager.PHPInstall{
		{Version: "8.6.1", Binary: worker, SAPI: "cgi-fcgi"},
		{Version: "8.7.0", Binary: worker, SAPI: "cgi-fcgi"},
	})
	root := t.TempDir()
	mgr.SetDomainPool("source.test", true) // never a php-fpm socket of this machine
	dp, err := mgr.AssignDomainWithRoot("source.test", "8.7.0", root)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.StartDomain("source.test"); err != nil {
		t.Fatal(err)
	}
	e := newHostConflictEnv(t, []config.Domain{{Host: "source.test", Type: "php", Root: root, PHP: config.PHPConfig{
		FPMAddress: dp.ListenAddr, Version: "8.7.0", Pool: config.PHPPoolDedicated,
		ConfigOverrides: map[string]string{"memory_limit": "300M"}}}})
	e.s.SetPHPManager(mgr)
	return e, mgr, dp.ListenAddr
}

func siteConfig(s *Server, host string) config.Domain {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	for _, d := range s.config.Domains {
		if d.Host == host {
			return d
		}
	}
	return config.Domain{}
}

func siteWorker(mgr *phpmanager.Manager, host string) (out phpmanager.DomainPHP) {
	for _, dp := range mgr.GetDomainInstances() {
		if dp.Domain == host {
			out = dp
		}
	}
	return out
}

// F72999: a clone copied the source's php settings with its fpm_address, so it
// ran in the source site's own worker: with that site's sessions and limits, and
// without PHP once the source was stopped or deleted.
func TestCloneGetsItsOwnPHPWorker(t *testing.T) {
	e, mgr, sourceAddr := phpSiteEnv(t)
	result := &migrate.CloneResult{Status: "done"}
	// The source named the way the files lookup accepts it.
	e.s.autoCreateDomainForClone(&migrate.CloneRequest{SourceDomain: "SOURCE.test.", TargetDomain: "clone.test", TargetRoot: t.TempDir()}, result)
	got, wk := siteConfig(e.s, "clone.test"), siteWorker(mgr, "clone.test")
	if result.Status != "done" || got.Type != "php" {
		t.Fatalf("control: %+v %+v", result, got)
	}
	t.Log("CONTROL OK")
	t.Logf("EXPECTED: a running PHP 8.7.0 worker of its own, not %s\nACTUAL: fpm_address=%q worker=%q version=%q running=%v overrides=%v",
		sourceAddr, got.PHP.FPMAddress, wk.ListenAddr, wk.Version, wk.Running, wk.ConfigOverrides)
	if got.PHP.FPMAddress == sourceAddr || got.PHP.FPMAddress == "" || got.PHP.FPMAddress != wk.ListenAddr ||
		wk.Version != "8.7.0" || !wk.Running || wk.ConfigOverrides["memory_limit"] != "300M" || got.PHP.Version != "8.7.0" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	if src := siteWorker(mgr, "source.test"); src.ListenAddr != sourceAddr || !src.Running {
		t.Fatalf("source worker changed: %+v", src)
	}
	// The next start reads the saved file, not this memory.
	saved, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	onDisk := ""
	for _, d := range saved.Domains {
		if d.Host == "clone.test" {
			onDisk = d.PHP.FPMAddress
		}
	}
	if onDisk != wk.ListenAddr {
		t.Fatalf("PROBLEM CONFIRMED: saved fpm_address = %q, want %q", onDisk, wk.ListenAddr)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// A clone that could not be saved leaves no worker behind.
func TestUnsavedCloneLeavesNoPHPWorker(t *testing.T) {
	e, mgr, _ := phpSiteEnv(t)
	blockConfigPath(t, e.cfgPath)
	result := &migrate.CloneResult{Status: "done"}
	e.s.autoCreateDomainForClone(&migrate.CloneRequest{SourceDomain: "source.test", TargetDomain: "clone.test", TargetRoot: t.TempDir()}, result)
	if result.Status != "error" || hasDomain(e.s, "clone.test") || siteWorker(mgr, "clone.test").Domain != "" || !siteWorker(mgr, "source.test").Running {
		t.Fatalf("result %+v, workers %+v", result, mgr.GetDomainInstances())
	}
}

// A source on an address UWAS does not manage (a PHP container) is shared, as
// it is between any two sites that name it.
func TestCloneKeepsExternalPHPAddress(t *testing.T) {
	e, mgr, _ := phpSiteEnv(t)
	e.s.configMu.Lock()
	e.s.config.Domains[0].PHP = config.PHPConfig{FPMAddress: "php:9000"}
	e.s.configMu.Unlock()
	mgr.UnassignDomain("source.test")
	mgr.SetDomainPool("source.test", false)
	mgr.RegisterExistingDomain("source.test", "8.6.1", "php:9000", "", nil)
	e.s.autoCreateDomainForClone(&migrate.CloneRequest{SourceDomain: "source.test", TargetDomain: "clone.test", TargetRoot: t.TempDir()}, &migrate.CloneResult{Status: "done"})
	if got := siteConfig(e.s, "clone.test").PHP.FPMAddress; got != "php:9000" || siteWorker(mgr, "clone.test").ListenAddr != got {
		t.Fatalf("clone fpm_address = %q, worker %+v", got, siteWorker(mgr, "clone.test"))
	}
}

// F72999, the other two ways a site is registered: PHP sites added by the bulk
// import and the cPanel import had no PHP address at all, so every page was a
// 502 until UWAS was restarted.
func TestImportedPHPSitesGetPHP(t *testing.T) {
	e, mgr, _ := phpSiteEnv(t)
	rec := httptest.NewRecorder()
	e.s.handleBulkDomainImport(rec, totpActivationReq("POST", "/api/v1/domains/bulk-import",
		`{"domains":[{"host":"static.test","type":"static"},{"host":"bulk.test","type":"php"}]}`, "admin"))
	if rec.Code != http.StatusOK || siteConfig(e.s, "static.test").PHP.FPMAddress != "" || siteWorker(mgr, "static.test").Domain != "" {
		t.Fatalf("control: %d %s", rec.Code, rec.Body)
	}
	t.Log("CONTROL OK")
	got, wk := siteConfig(e.s, "bulk.test"), siteWorker(mgr, "bulk.test")
	t.Logf("EXPECTED: an assigned PHP address\nACTUAL: fpm_address=%q assigned=%q", got.PHP.FPMAddress, wk.ListenAddr)
	if got.PHP.FPMAddress == "" || got.PHP.FPMAddress != wk.ListenAddr {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73003: imported sites whose configuration could not be saved stayed in
// memory: unserved, reported as "skipped" on the next try, and written to disk
// by the next unrelated save.
func TestBulkImportRolledBackWhenNotSaved(t *testing.T) {
	s := testServer()
	p := filepath.Join(t.TempDir(), "uwas.yaml")
	s.SetConfigPath(p)
	blockConfigPath(t, p)
	run := func() (int, []string) {
		rec := httptest.NewRecorder()
		s.handleBulkDomainImport(rec, totpActivationReq("POST", "/api/v1/domains/bulk-import", bulkImportBody, "admin"))
		var out struct {
			Added []string `json:"added"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out.Added
	}
	before := len(s.config.Domains)
	if code, _ := run(); code != http.StatusInternalServerError {
		t.Fatalf("control: unwritable config = %d, want 500", code)
	}
	t.Log("CONTROL OK")
	kept := len(s.config.Domains) - before
	if err := os.RemoveAll(p); err != nil {
		t.Fatal(err)
	}
	code, added := run()
	t.Logf("EXPECTED: 0 sites kept, the retry adds 1\nACTUAL: %d kept, the retry (%d) adds %d", kept, code, len(added))
	if kept != 0 || code != http.StatusOK || len(added) != 1 {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73004: a manual certificate that was never loaded (missing or unreadable
// files) was listed as active while TLS for the site failed.
func TestManualCertNotLoadedIsNotActive(t *testing.T) {
	certPEM, keyPEM := cpanelSelfSigned(t, "ok.test", time.Now().Add(90*24*time.Hour))
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	for p, b := range map[string]string{crt: certPEM, key: keyPEM} {
		if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	domains := []config.Domain{
		{Host: "ok.test", SSL: config.SSLConfig{Mode: "manual", Cert: crt, Key: key}},
		{Host: "broken.test", SSL: config.SSLConfig{Mode: "manual", Cert: filepath.Join(dir, "gone.pem"), Key: key}},
	}
	s := testServer()
	s.config.Domains = domains
	m := uwastls.NewManager(config.ACMEConfig{Storage: t.TempDir()}, domains, logger.New("error", "text"))
	m.LoadManualCerts()
	s.SetTLSManager(m)
	rec := httptest.NewRecorder()
	s.handleCerts(rec, withAdminContext(httptest.NewRequest("GET", "/api/v1/certs", nil)))
	var list []struct{ Host, Status string }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	status := map[string]string{}
	for _, c := range list {
		status[c.Host] = c.Status
	}
	if status["ok.test"] != "active" || status["www.ok.test"] != "active" {
		t.Fatalf("control: %v", status)
	}
	t.Log("CONTROL OK")
	t.Logf("EXPECTED: error\nACTUAL: %s", status["broken.test"])
	if status["broken.test"] != "error" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
