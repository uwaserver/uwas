package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

func softwareInstanceForTest(t *testing.T, name string) softwareInstance {
	t.Helper()
	origRoot, origBackup := softwareLibraryRoot, softwareBackupRoot
	softwareLibraryRoot, softwareBackupRoot = t.TempDir(), t.TempDir()
	t.Cleanup(func() { softwareLibraryRoot, softwareBackupRoot = origRoot, origBackup })
	dir := filepath.Join(softwareLibraryRoot, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	inst := softwareInstance{Name: name, TemplateID: "uptime-kuma", Dir: dir, ComposeFile: filepath.Join(dir, "docker-compose.yml"),
		Project: "uwas-" + name, HasWeb: true, HostPort: 3001}
	if err := os.WriteFile(inst.ComposeFile, []byte(composeUptimeKuma(softwareInstallRequest{HostPort: 3001}, softwareTemplate{WebPort: 3001})), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveSoftwareInstance(inst); err != nil {
		t.Fatal(err)
	}
	return inst
}

// F72974: a software domain that was deleted on the Domains page is still named
// in the instance, so connecting it again answered success and created nothing.
func TestSoftwareReconnectAfterDomainDeleted(t *testing.T) {
	s := testServer()
	softwareInstanceForTest(t, "kuma")
	connect := func() int {
		req := httptest.NewRequest("POST", "/api/v1/software/kuma/domain", strings.NewReader(`{"domain":"kuma.example.com"}`))
		req.SetPathValue("name", "kuma")
		rec := httptest.NewRecorder()
		s.handleSoftwareDomainConnect(rec, withAdminContext(req))
		return rec.Code
	}
	count := func() (n int) {
		s.configMu.RLock()
		defer s.configMu.RUnlock()
		for _, d := range s.config.Domains {
			if d.Host == "kuma.example.com" {
				n++
			}
		}
		return n
	}
	if code := connect(); code != http.StatusOK || count() != 1 {
		t.Fatalf("control: connect = %d, domains = %d", code, count())
	}
	if code := connect(); code != http.StatusOK || count() != 1 {
		t.Fatalf("control: connecting twice = %d, domains = %d", code, count())
	}
	t.Log("CONTROL OK")
	s.configMu.Lock()
	kept := []config.Domain{}
	for _, d := range s.config.Domains {
		if d.Host != "kuma.example.com" {
			kept = append(kept, d)
		}
	}
	s.config.Domains = kept
	s.configMu.Unlock()

	code := connect()
	t.Logf("EXPECTED: 200 and 1 domain\nACTUAL: %d and %d", code, count())
	if code != http.StatusOK || count() != 1 {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F72975: the volume name of a long instance name was cut to 64 characters, so
// backups read a new empty volume, and removing the software with its volumes
// deleted the real one after such a backup. Compose names volumes
// <project>_<key>, uncut.
func TestSoftwareBackupNamesTheRealVolume(t *testing.T) {
	for _, name := range []string{"kuma", strings.Repeat("a", 60)} {
		inst := softwareInstanceForTest(t, name)
		calls := stubSoftwareCompose(t, "ok\n", 0)
		if _, err := createSoftwareBackup(inst); err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, c := range *calls {
			for _, a := range c.Args {
				if v, ok := strings.CutSuffix(a, ":/data:ro"); ok {
					got = v
				}
			}
		}
		want := inst.Project + "_uptime-kuma-data"
		t.Logf("EXPECTED: %s\nACTUAL: %s", want, got)
		if got != want {
			t.Fatal("PROBLEM CONFIRMED")
		}
		if name == "kuma" {
			t.Log("CONTROL OK")
		}
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// Edge case of F72974: the hostname now belongs to another site, so connecting
// is refused and that site stays as it is.
func TestSoftwareReconnectHostnameTakenByAnotherSite(t *testing.T) {
	s := testServer()
	inst := softwareInstanceForTest(t, "kuma")
	inst.Domain = "kuma.example.com"
	if err := saveSoftwareInstance(inst); err != nil {
		t.Fatal(err)
	}
	s.config.Domains = []config.Domain{{Host: "kuma.example.com", Type: "static", Root: t.TempDir()}}
	req := httptest.NewRequest("POST", "/api/v1/software/kuma/domain", strings.NewReader(`{"domain":"kuma.example.com"}`))
	req.SetPathValue("name", "kuma")
	rec := httptest.NewRecorder()
	s.handleSoftwareDomainConnect(rec, withAdminContext(req))
	if rec.Code != http.StatusBadRequest || len(s.config.Domains) != 1 || s.config.Domains[0].Type != "static" {
		t.Fatalf("code %d %s, domains %+v", rec.Code, rec.Body, s.config.Domains)
	}
}
