package admin

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	cfadmin "github.com/uwaserver/uwas/internal/admin/cloudflare"
	cfintegration "github.com/uwaserver/uwas/internal/cloudflare"
)

// No test of this package may reach the real package manager.
func init() {
	cfadmin.InstallCloudflaredFn = func() (cfintegration.CloudflaredInfo, error) {
		return cfintegration.CloudflaredInfo{}, errors.New("cloudflared install is disabled in tests")
	}
}

// F73160: since the handlers moved into their own package the status no longer
// said whether cloudflared is installed and the install route answered 501. The
// panel keeps "New Tunnel" and "Start" disabled without that field, so tunnels
// could not be used from it at all.
func TestCloudflaredIsReportedAndInstallable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the automatic install is Linux only")
	}
	disconnectCloudflare(t)
	stub := cfadmin.InstallCloudflaredFn
	cfadmin.InstallCloudflaredFn = cfintegration.InstallCloudflared // on fakes, see PATH below
	t.Cleanup(func() { cfadmin.InstallCloudflaredFn = stub })
	bin := t.TempDir()
	script := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Nothing but fakes on PATH: "sh -c" runs no command, and apt-get install
	// provides the binary.
	script("sh", "exit 0")
	script("apt-get", `[ "$1" = install ] && { printf '#!/bin/sh\necho "cloudflared version 9.9.9 (built x)"\n' > '`+bin+`/cloudflared'; /bin/chmod 755 '`+bin+`/cloudflared'; }; exit 0`)
	t.Setenv("PATH", bin)

	s := testServer()
	do := func(method, path string) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}
	const status, install = "/api/v1/cloudflare/status", "/api/v1/cloudflare/cloudflared/install"
	code, st := do("GET", status)
	if code != 200 || st["connected"] != false || st["cloudflared_installed"] == true {
		t.Fatalf("control: status without cloudflared: %d %v", code, st)
	}
	t.Log("CONTROL OK")

	code, info := do("POST", install)
	t.Logf("EXPECTED: 200, installed, version 9.9.9\nACTUAL: %d %v", code, info)
	if code != 200 || info["installed"] != true || info["version"] != "9.9.9" {
		t.Error("PROBLEM CONFIRMED: cloudflared cannot be installed")
		script("cloudflared", `echo "cloudflared version 9.9.9 (built x)"`)
	}
	for _, connected := range []bool{false, true} {
		if connected {
			cfDelSetState()
		}
		_, st = do("GET", status)
		t.Logf("EXPECTED: connected=%v cloudflared_installed=true cloudflared_version=9.9.9\nACTUAL: %v", connected, st)
		if st["connected"] != connected || st["cloudflared_installed"] != true || st["cloudflared_version"] != "9.9.9" {
			t.Error("PROBLEM CONFIRMED: the status does not report the installed cloudflared")
		}
	}
	if !t.Failed() {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}
