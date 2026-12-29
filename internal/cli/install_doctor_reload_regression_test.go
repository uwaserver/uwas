package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// F73691: "--no-start: install but do not start the service" (and a declined
// "Start UWAS now?") stopped the running server and left it down.
func TestInstallWithoutStartLeavesTheServerRunning(t *testing.T) {
	run := func(stdin string, args ...string) (stops int, out string) {
		started := true
		installRootLinuxEnv(t, func(name string, arg ...string) *exec.Cmd {
			if name == "systemctl" {
				switch arg[0] {
				case "stop":
					stops++
					started = false
				case "start":
					started = true
				case "is-active":
					if started {
						return exec.Command("printf", "active")
					}
					return exec.Command("printf", "inactive")
				}
			}
			return exec.Command("true")
		})
		installIsTTY = func() bool { return stdin != "" }
		feedStdin(t, stdin, func() {
			out = captureStdout(t, func() {
				if err := installUWAS(append(args, "--no-config")); err != nil {
					t.Fatal(err)
				}
			})
		})
		return stops, out
	}
	if stops, _ := run(""); stops != 1 {
		t.Fatalf("control: an ordinary install stopped the old server %d times, want 1", stops)
	}
	for name, got := range map[string]func() (int, string){
		"--no-start":      func() (int, string) { return run("", "--no-start") },
		"prompt declined": func() (int, string) { return run("n\n") },
	} {
		stops, out := got()
		if stops != 0 {
			t.Errorf("%s: the running server was stopped", name)
		}
		if !strings.Contains(out, "systemctl restart uwas") {
			t.Errorf("%s: the summary does not say that the old binary still runs:\n%s", name, out)
		}
	}
}

// F73692: the installer copied legacy domain files whose host the installed
// configuration already has, or that do not parse; the server then refused its
// configuration and did not start.
func TestMigrateLegacyKeepsTheConfigLoadable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	legacy := filepath.Join(home, ".uwas")
	etc := filepath.Join(home, "etc")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	domain := func(host string) string {
		return "host: " + host + "\ntype: static\nroot: /var/www/x\nssl:\n  mode: \"off\"\n"
	}
	inline := func(host string) string {
		return "  - host: " + host + "\n    type: static\n    root: /var/www/x\n    ssl:\n      mode: \"off\"\n"
	}
	cfg := filepath.Join(etc, "uwas.yaml")
	write(cfg, "global:\n  http_listen: \":80\"\ndomains:\n"+inline("main.test"))
	write(filepath.Join(etc, "domains.d", "shop.yaml"), domain("shop.test"))
	write(filepath.Join(legacy, "domains.d", "new.yaml"), domain("new.test")) // control
	write(filepath.Join(legacy, "domains.d", "main.yaml"), domain("Main.test"))
	write(filepath.Join(legacy, "domains.d", "shop.test.yml"), domain("shop.test"))
	write(filepath.Join(legacy, "domains.d", "torn.yaml"), "host: [torn\n")
	write(filepath.Join(legacy, "uwas.yaml"), "domains:\n"+inline("new.test")+inline("shop.test")+inline("inline.test"))

	out := captureStdout(t, func() { migrateLegacyConfigs(filepath.Join(etc, "domains.d"), cfg) })
	c, err := config.Load(cfg)
	if err != nil {
		t.Fatalf("the server cannot start after the migration: %v", err)
	}
	var hosts []string
	for _, d := range c.Domains {
		hosts = append(hosts, d.Host)
	}
	for _, want := range []string{"main.test", "shop.test", "new.test", "inline.test"} {
		if n := strings.Count(" "+strings.Join(hosts, " ")+" ", " "+want+" "); n != 1 {
			t.Errorf("%s is configured %d times, want 1 (%v)", want, n, hosts)
		}
	}
	for _, want := range []string{"Main.test is already configured", "torn.yaml", "Migrated 2 "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(legacy, "domains.d", "main.yaml")); err != nil {
		t.Errorf("a file that was not migrated was renamed: %v", err)
	}
}

// F73693: dig exits 9 when no DNS server answers; Doctor said "dig not available".
func TestDoctorDNSServerDoesNotAnswer(t *testing.T) {
	orig := doctorExecCommand
	t.Cleanup(func() { doctorExecCommand = orig })
	for name, tc := range map[string]struct {
		cmd  *exec.Cmd
		want string
	}{
		"control: no dig":  {exec.Command(filepath.Join(t.TempDir(), "dig")), "warn"},
		"control: working": {exec.Command("echo", "172.65.32.248"), "ok"},
		"no answer":        {exec.Command("sh", "-c", "echo ';; no servers could be reached'; exit 9"), "fail"},
	} {
		doctorExecCommand = func(string, ...string) *exec.Cmd { return tc.cmd }
		if c := checkCLI_DNS(); c.status != tc.want {
			t.Errorf("%s: %s %q, want %s", name, c.status, c.message, tc.want)
		}
	}
}

// F73694: a reload answers when it is done, which can take as long as the
// client's general deadline; "uwas reload" then reported a failure.
func TestReloadOutlastsTheGeneralDeadline(t *testing.T) {
	orig := apiHTTPClient
	apiHTTPClient = &http.Client{Timeout: 50 * time.Millisecond}
	defer func() { apiHTTPClient = orig }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done(): // the client gave up
		case <-time.After(300 * time.Millisecond):
			_, _ = w.Write([]byte(`{"status":"reloaded"}`))
		}
	}))
	defer srv.Close()
	if _, err := apiRequest("GET", srv.URL, "", nil); err == nil {
		t.Fatal("control: the general deadline did not apply")
	}
	var err error
	out := captureStdout(t, func() { err = (&ReloadCommand{}).Run([]string{"--api-url", srv.URL}) })
	if err != nil || !strings.Contains(out, "reloaded") {
		t.Fatalf("reload: %v, output %q", err, out)
	}
}

// F73695: the address of a panel with its own certificate was shown with
// http://, and comments and ${VAR} references as part of the key.
func TestShownDashboardAddressAndKey(t *testing.T) {
	t.Setenv("INSTALL_SUMMARY_KEY", "s3cret")
	read := func(admin string) configCreds {
		p := filepath.Join(t.TempDir(), "uwas.yaml")
		if err := os.WriteFile(p, []byte("global:\n  admin:\n"+admin), 0o600); err != nil {
			t.Fatal(err)
		}
		return extractCredsFromConfig(p)
	}
	if c := read("    listen: \"127.0.0.1:9443\"\n    api_key: \"plain\"\n"); c != (configCreds{apiKey: "plain", adminHost: "127.0.0.1", adminPort: "9443", scheme: "http"}) {
		t.Fatalf("control: %+v", c)
	}
	c := read("    listen: 0.0.0.0:9443 # all\n    api_key: ${INSTALL_SUMMARY_KEY}\n    pin_code: \"012345\" # keep\n    tls_cert: /c.pem\n    tls_key: /k.pem\n")
	if c != (configCreds{apiKey: "s3cret", pinCode: "012345", adminHost: "0.0.0.0", adminPort: "9443", scheme: "https"}) {
		t.Errorf("summary: %+v", c)
	}

	cfg := &config.Config{}
	cfg.Global.Admin.Enabled, cfg.Global.Admin.Listen = true, "127.0.0.1:9443"
	banner := func() string { return captureStdout(t, func() { PrintBanner(cfg, "x") }) }
	if out := banner(); !strings.Contains(out, "http://127.0.0.1:9443/") {
		t.Fatalf("control: %s", out)
	}
	cfg.Global.Admin.TLSCert, cfg.Global.Admin.TLSKey = "/c.pem", "/k.pem"
	if out := banner(); !strings.Contains(out, "https://127.0.0.1:9443/") {
		t.Errorf("banner of a panel with a certificate: %s", out)
	}
}

// F73696: "yes" at the uninstaller's [y/N] question cancelled it.
func TestUninstallAcceptsYes(t *testing.T) {
	run := func(answer string) (removed int) {
		installRootLinuxEnv(t, func(string, ...string) *exec.Cmd { return exec.Command("true") })
		origRemove, origAll := installOsRemove, installOsRemoveAll
		defer func() { installOsRemove, installOsRemoveAll = origRemove, origAll }()
		installOsRemove = func(string) error { removed++; return nil }
		installOsRemoveAll = func(string) error { return nil }
		feedStdin(t, answer+"\n", func() {
			_ = captureStdout(t, func() {
				if err := (&UninstallCmd{}).Run(nil); err != nil {
					t.Fatal(err)
				}
			})
		})
		return removed
	}
	if run("y") != 3 || run("no") != 0 || run("") != 0 {
		t.Fatal("control: y, no and an empty answer")
	}
	if run("yes") != 3 {
		t.Error(`"yes" removed nothing`)
	}
}
