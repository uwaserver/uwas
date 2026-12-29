package server

import (
	"io"
	"net"
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// F72943, F73806, F73807: a site answered with another PHP version than the one
// assigned to it: through Debian's php-fpm.sock, which is one version's socket,
// after a patch update of its own version, and when that version was removed.
func TestSiteRunsOnlyOnItsAssignedPHP(t *testing.T) {
	dir, err := os.MkdirTemp("", "uwas-php") // short: unix socket path limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Cleanup(phpmanager.SetFPMRunDirForTesting(dir))
	serve := func(l net.Listener, body string) {
		go fcgi.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }))
		t.Cleanup(func() { l.Close() })
	}
	sock83, generic := filepath.Join(dir, "php8.3-fpm.sock"), filepath.Join(dir, "php-fpm.sock")
	l83, err := net.Listen("unix", sock83)
	if err != nil {
		t.Fatal(err)
	}
	serve(l83, "PHP 8.3")
	if err := os.Symlink(sock83, generic); err != nil {
		t.Fatal(err)
	}
	external, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serve(external, "EXTERNAL")
	// Stands in for php-cgi and binds nothing; the test answers on its address.
	bin := filepath.Join(dir, "php-cgi")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 300\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "site")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.php"), []byte("<?php"), 0o644); err != nil {
		t.Fatal(err)
	}

	yaml := "global:\n  log_level: error\n  log_format: text\n  worker_count: \"1\"\ndomains:\n"
	for _, d := range [][3]string{
		{"plain.test", "", "unix:" + generic},
		{"right.test", "8.3.6", "unix:" + generic},
		{"named.test", "8.2.20", "unix:" + sock83}, // the operator named the socket
		{"external.test", "7.4.33", external.Addr().String()},
		{"generic.test", "8.2.20", "unix:" + generic},
		{"patched.test", "8.2.20", "127.0.0.1:1"},
		{"gone.test", "8.1.9", "unix:" + generic},
		{"gone-port.test", "8.1.9", "127.0.0.1:1"},
	} {
		yaml += "  - {host: " + d[0] + ", type: php, root: " + root + ", ssl: {mode: \"off\"}, php: {version: \"" + d[1] + "\", fpm_address: \"" + d[2] + "\"}}\n"
	}
	cfgPath := filepath.Join(dir, "uwas.yaml")
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s := New(cfg, logger.New("error", "text"))
	t.Cleanup(func() { s.cancel() })
	s.SetConfigPath(cfgPath)
	s.phpMgr.StopAll()
	s.phpMgr = phpmanager.New(s.logger)
	t.Cleanup(s.phpMgr.StopAll)
	s.phpMgr.SetInstallationsForTesting([]phpmanager.PHPInstall{
		{Version: "8.3.6", Binary: "/nonexistent/php-fpm8.3", SAPI: "fpm-fcgi"},
		{Version: "8.2.21", Binary: bin, SAPI: "cgi-fcgi"}, // 8.2.20 before an update
	})
	if cfg, err = config.Load(cfgPath); err != nil { // New has assigned the host's own PHP
		t.Fatal(err)
	}
	s.config.Domains = cfg.Domains
	s.vhosts.Update(s.config.Domains)
	s.autoAssignPHP(s.phpMgr, s.config)
	s.php.SetDomains(s.config.Domains)
	s.handler = s.buildMiddlewareChain()

	served := map[string]bool{}
	get := func(host string) string {
		if addr := s.phpMgr.RunningAddrForDomain(host); addr != "" && !strings.HasPrefix(addr, "unix:") && !served[addr] {
			if l, err := net.Listen("tcp", addr); err == nil {
				served[addr] = true
				version := ""
				for _, in := range s.phpMgr.GetDomainInstances() {
					if in.Domain == host {
						version = in.Version
					}
				}
				serve(l, "WORKER "+version)
			}
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/index.php", nil)
		req.Host = host
		req.Header.Set("User-Agent", "test")
		s.handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			return http.StatusText(rec.Code) + ": " + rec.Body.String()
		}
		return rec.Body.String()
	}
	check := func(when string) {
		t.Helper()
		for host, want := range map[string]string{
			"plain.test": "PHP 8.3", "right.test": "PHP 8.3", "named.test": "PHP 8.3", "external.test": "EXTERNAL",
			"generic.test": "WORKER 8.2.21", "patched.test": "WORKER 8.2.21",
		} {
			if got := get(host); got != want {
				t.Errorf("%s: %s answered %q, want %q", when, host, got, want)
			}
		}
		for _, host := range []string{"gone.test", "gone-port.test"} {
			if got := get(host); !strings.HasPrefix(got, "Service Unavailable") || !strings.Contains(got, "PHP 8.1") {
				t.Errorf("%s: %s answered %q, want an error naming PHP 8.1", when, host, got)
			}
		}
	}
	check("at startup")
	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	check("after a reload")

	// Another version chosen in the panel ends the error.
	if _, err := s.phpMgr.AssignDomainWithRoot("gone.test", "8.3", root); err != nil {
		t.Fatal(err)
	}
	if got := get("gone.test"); got != "PHP 8.3" {
		t.Errorf("after choosing 8.3: %q", got)
	}
}
