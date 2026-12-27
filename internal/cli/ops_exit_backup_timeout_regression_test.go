package cli

import (
	"archive/tar"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// F73069: `uwas php install` as an ordinary user installed nothing and exited 0,
// so a provisioning script went on as if PHP were there.
func TestPHPInstallWithoutRootFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("needs an unprivileged user")
	}
	ran := false
	orig := phpRunInstall
	phpRunInstall = func(string) (string, error) { ran = true; return "", nil }
	defer func() { phpRunInstall = orig }()

	var infoErr, err error
	captureStdout(t, func() { infoErr = (&PHPCommand{}).Run([]string{"install-info", "8.4"}) })
	if infoErr != nil {
		t.Fatalf("control: install-info needs no root: %v", infoErr)
	}
	t.Log("CONTROL OK")
	captureStdout(t, func() { err = (&PHPCommand{}).Run([]string{"install", "8.4"}) })
	t.Logf("EXPECTED: an error, nothing installed\nACTUAL: err=%v ran=%v", err, ran)
	if err == nil || ran {
		t.Fatal("PROBLEM CONFIRMED: php install without root reported success")
	}
	if !strings.Contains(err.Error(), "sudo uwas php install 8.4") {
		t.Fatalf("error does not say what to run: %v", err)
	}
}

// F73070: uninstall removed the unit and the binary and said "Service stopped"
// while the server it could not stop kept running.
func TestUninstallRefusesWhileServiceIsRunning(t *testing.T) {
	origGOOS, origGetuid, origRemove, origRemoveAll, origCmd := installRuntimeGOOS, installOsGetuid, installOsRemove, installOsRemoveAll, installExecCommand
	defer func() {
		installRuntimeGOOS, installOsGetuid, installOsRemove, installOsRemoveAll, installExecCommand = origGOOS, origGetuid, origRemove, origRemoveAll, origCmd
	}()
	installRuntimeGOOS = "linux"
	installOsGetuid = func() int { return 0 }

	run := func(stopExit, state string) (removed int, out string, err error) {
		installOsRemove = func(string) error { removed++; return nil }
		installOsRemoveAll = func(string) error { removed++; return nil }
		installExecCommand = func(name string, args ...string) *exec.Cmd {
			switch args[0] {
			case "stop":
				return exec.Command("sh", "-c", "exit "+stopExit)
			case "is-active":
				return exec.Command("sh", "-c", `echo "$1"; [ "$1" = active ]`, "sh", state)
			}
			return exec.Command("true")
		}
		out = captureStdout(t, func() {
			feedStdin(t, "y\n", func() { err = (&UninstallCmd{}).Run(nil) })
		})
		return
	}
	// Stopped, already stopped, failed earlier, and no such unit (exit 5).
	for _, c := range [][2]string{{"0", "inactive"}, {"0", "failed"}, {"5", "inactive"}, {"5", "unknown"}, {"1", ""}} {
		if n, out, err := run(c[0], c[1]); err != nil || n == 0 || !strings.Contains(out, "UWAS uninstalled") {
			t.Fatalf("control stop=%s state=%q: removed=%d err=%v\n%s", c[0], c[1], n, err, out)
		}
	}
	t.Log("CONTROL OK")
	for _, state := range []string{"active", "deactivating", "activating", "reloading"} {
		n, out, err := run("1", state)
		t.Logf("EXPECTED: an error, 0 removed\nACTUAL: err=%v removed=%d", err, n)
		if err == nil || n != 0 || strings.Contains(out, "Service stopped") {
			t.Fatalf("PROBLEM CONFIRMED: %s service, uninstall went on:\n%s", state, out)
		}
	}
}

func tarModes(t *testing.T, path string) map[string]int64 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for tr := tar.NewReader(gr); ; {
		h, err := tr.Next()
		if err != nil {
			return got
		}
		got[h.Name] = h.Mode
	}
}

// F73071: the .env next to the config holds UWAS_ADMIN_KEY and whatever the
// config refers to as ${VAR}. A backup without it restored a config the server
// could not resolve and a CLI that was refused.
func TestBackupContainsEnvFile(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "uwas.yaml")
	certs := filepath.Join(dir, "certs")
	if err := os.MkdirAll(certs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("global:\n  admin:\n    api_key: ${UWAS_ADMIN_KEY}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backup := func() (string, map[string]int64) {
		out := filepath.Join(t.TempDir(), "b.tar.gz")
		if err := createBackup(out, cfg, certs); err != nil {
			t.Fatal(err)
		}
		return out, tarModes(t, out)
	}
	if _, got := backup(); len(got) != 1 {
		t.Fatalf("control: no .env, want only the config: %v", got)
	}
	t.Log("CONTROL OK")
	const env = "UWAS_ADMIN_KEY=k-123\nUWAS_ADMIN_PIN=4711\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	out, got := backup()
	t.Logf("EXPECTED: config/.env in the archive\nACTUAL: %v", got)
	if _, ok := got["config/.env"]; !ok {
		t.Fatal("PROBLEM CONFIRMED: the .env file is not in the backup")
	}
	dst := t.TempDir()
	if err := restoreBackup(out, dst, filepath.Join(dst, "certs")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dst, ".env"))
	if err != nil || string(raw) != env {
		t.Fatalf("restored .env = %q, %v", raw, err)
	}
	if fi, _ := os.Stat(filepath.Join(dst, ".env")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("restored .env mode %v, want 0600", fi.Mode().Perm())
	}
	// Without a config the .env alone is still "nothing to back up".
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if n, err := createBackupCount(filepath.Join(t.TempDir(), "c.tar.gz"), cfg, certs); err != nil || n != 0 {
		t.Fatalf("missing config: n=%d err=%v, want 0", n, err)
	}
}

// F73074: the server answers a renewal only once the CA has issued the
// certificate, and gives up on it when the client disconnects. The CLI hung up
// after its general 15 s deadline, so a slow issuance never succeeded.
func TestSlowCertRenewAndDomainRemoveAreAwaited(t *testing.T) {
	orig := apiHTTPClient
	apiHTTPClient = &http.Client{Timeout: 100 * time.Millisecond}
	defer func() { apiHTTPClient = orig }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path == "/slow" {
			select {
			case <-time.After(400 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		_, _ = w.Write([]byte(`{"status":"renewed"}`))
	}))
	defer srv.Close()
	if _, err := apiRequest("GET", srv.URL+"/slow", "k", nil); err == nil {
		t.Fatal("control: the general deadline must still apply")
	}
	if _, err := apiRequest("GET", srv.URL+"/fast", "k", nil); err != nil {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK")
	for name, cmd := range map[string]func() error{
		"cert renew": func() error {
			return (&CertCommand{}).Run([]string{"renew", "a.test", "--api-url", srv.URL, "--api-key", "k"})
		},
		"domain remove": func() error {
			return (&DomainCommand{}).Run([]string{"remove", "a.test", "--cleanup", "--api-url", srv.URL, "--api-key", "k"})
		},
	} {
		var err error
		captureStdout(t, func() { err = cmd() })
		t.Logf("EXPECTED: %s waits\nACTUAL: %v", name, err)
		if err != nil {
			t.Fatalf("PROBLEM CONFIRMED: %s gave up on a working server: %v", name, err)
		}
	}
}

// F73075: --cleanup deletes the site directory since 0.11.45, but the help
// promised it "never deletes the document root" and nothing said what was gone.
func TestDomainRemoveCleanupTellsWhatItDeletes(t *testing.T) {
	answer := `{"status":"deleted"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	remove := func() string {
		return captureStdout(t, func() {
			if err := (&DomainCommand{}).Run([]string{"remove", "a.test", "--cleanup", "--api-url", srv.URL, "--api-key", "k"}); err != nil {
				t.Fatal(err)
			}
		})
	}
	if out := remove(); out != "Domain removed: a.test\n" {
		t.Fatalf("control: %q", out)
	}
	t.Log("CONTROL OK")
	help := (&DomainCommand{}).Help()
	answer = `{"status":"deleted","removed":["/var/www/a.test"],"kept":["/srv/shared"]}`
	out := remove()
	t.Logf("EXPECTED: help and output name the deleted files\nACTUAL: %s", out)
	if strings.Contains(help, "never deletes the document root") || !strings.Contains(help, "deletes the site directory") {
		t.Fatalf("PROBLEM CONFIRMED: the help denies the deletion:\n%s", help)
	}
	if !strings.Contains(out, "Deleted: /var/www/a.test") || !strings.Contains(out, "Kept: /srv/shared") {
		t.Fatalf("PROBLEM CONFIRMED: deleted files not reported: %q", out)
	}
}
