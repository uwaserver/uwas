package server

import (
	"io"
	"net"
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// F72400: a reload kept routing a domain whose PHP worker UWAS started
// (php.pool: dedicated, or php-cgi on a port) to the address in the file, not
// to the port its worker listens on, and the site answered 502 until the
// next restart. A domain on an address of its own in the file follows the
// file.
func TestReloadKeepsManagedPHPWorkerAddress(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "site")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.php"), []byte("<?php"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A stand-in php-cgi the PHP manager starts; it binds nothing, and the
	// test answers FastCGI on the worker's address itself.
	bin := filepath.Join(dir, "php-cgi")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 300\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	serveFCGI := func(l net.Listener, body string) {
		go fcgi.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(func() { l.Close() })
	}
	shared, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveFCGI(shared, "SHARED POOL")

	cfgPath := filepath.Join(dir, "uwas.yaml")
	y := "global:\n  log_level: error\n  log_format: text\n  worker_count: \"1\"\ndomains:\n" +
		"  - host: shared.test\n    type: php\n    root: " + root + "\n    ssl:\n      mode: \"off\"\n    php:\n      fpm_address: " + shared.Addr().String() + "\n" +
		"  - host: own.test\n    type: php\n    root: " + root + "\n    ssl:\n      mode: \"off\"\n    php:\n      pool: dedicated\n"
	if err := os.WriteFile(cfgPath, []byte(y), 0o644); err != nil {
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
	s.phpMgr.SetInstallationsForTesting([]phpmanager.PHPInstall{{Version: "8.4.19", Binary: bin, SAPI: "cgi-fcgi"}})
	s.autoAssignPHP(s.phpMgr, s.config)
	s.php.SetDomains(s.config.Domains)
	s.handler = s.buildMiddlewareChain()

	workerAddr := s.phpMgr.RunningAddrForDomain("own.test")
	if workerAddr == "" {
		t.Fatal("dedicated worker not started")
	}
	wl, err := net.Listen("tcp", workerAddr)
	if err != nil {
		t.Fatalf("serve on the worker address: %v", err)
	}
	serveFCGI(wl, "DEDICATED WORKER")

	get := func(host string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, "/index.php", nil)
		req.Host = host
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		rec := httptest.NewRecorder()
		s.handleHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	if c, b := get("own.test"); c != http.StatusOK || b != "DEDICATED WORKER" {
		t.Fatalf("before reload: own.test %d %.80q", c, b)
	}

	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	if c, b := get("own.test"); c != http.StatusOK || b != "DEDICATED WORKER" {
		t.Errorf("after reload: own.test %d %.80q, want its worker's answer", c, b)
	}
	if c, b := get("shared.test"); c != http.StatusOK || b != "SHARED POOL" {
		t.Errorf("after reload: shared.test %d %.80q", c, b)
	}
}
