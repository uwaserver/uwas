package settings

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

type exportDeps struct {
	Deps
	mu  sync.RWMutex
	cfg *config.Config
}

func (d *exportDeps) RequireAdmin(http.ResponseWriter, *http.Request) bool { return true }
func (d *exportDeps) RLockConfig()                                         { d.mu.RLock() }
func (d *exportDeps) RUnlockConfig()                                       { d.mu.RUnlock() }
func (d *exportDeps) ConfigPtr() *config.Config                            { return d.cfg }
func (d *exportDeps) ByteSizeStr(config.ByteSize) string                   { return "" }

// F73154: the exported config is shared as a sanitized copy, but app env,
// canary upstream userinfo and php.ini passwords were written to it in clear.
func TestConfigExportOmitsAppEnvCanaryAndINICredentials(t *testing.T) {
	d := config.Domain{Host: "app.example", Type: "proxy"}
	d.App.Env = map[string]string{"DATABASE_URL": "postgres://u:CANARY-env@db/x"}
	d.PHP.Env = map[string]string{"DB_PASS": "CANARY-phpenv"}
	d.PHP.ConfigOverrides = map[string]string{"mysqli.default_pw": "CANARY-ini", "memory_limit": "256M"}
	d.Proxy.Upstreams = []config.Upstream{{Address: "http://u:CANARY-up@10.0.0.9:8080"}}
	d.Proxy.Canary.Upstreams = []config.Upstream{{Address: "http://u:CANARY-can@10.0.0.7:8080"}}
	deps := &exportDeps{cfg: &config.Config{Domains: []config.Domain{d, {Host: "plain.example", Type: "static"}}}}

	w := httptest.NewRecorder()
	New(deps).ConfigExport(w, httptest.NewRequest(http.MethodGet, "/", nil))
	out := w.Body.String()
	for _, want := range []string{"app.example", "plain.example", "10.0.0.9:8080", "10.0.0.7:8080", "256M"} {
		if !strings.Contains(out, want) {
			t.Fatalf("control: export lost %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "CANARY-up") || strings.Contains(out, "CANARY-phpenv") {
		t.Fatal("control: already redacted fields leaked")
	}
	t.Log("CONTROL OK")
	for _, secret := range []string{"CANARY-env", "CANARY-can", "CANARY-ini"} {
		t.Logf("%s in export: EXPECTED: false ACTUAL: %v", secret, strings.Contains(out, secret))
		if strings.Contains(out, secret) {
			t.Errorf("export leaks %s", secret)
		}
	}

	// The export is a copy: the live config keeps its values.
	live := deps.cfg.Domains[0]
	if live.App.Env["DATABASE_URL"] == "" || live.PHP.ConfigOverrides["mysqli.default_pw"] != "CANARY-ini" ||
		!strings.Contains(live.Proxy.Canary.Upstreams[0].Address, "CANARY-can") {
		t.Errorf("export changed the live config: %+v", live)
	}
}

// F73158: the Settings page edits these keys and PUT stores them, but GET did
// not return them. The page's fallback reads the YAML key of the same name and
// alerting.email_smtp_host is stored as email_smtp, so a saved SMTP host was
// always shown empty.
func TestSettingsGetReturnsAlertEmailSettings(t *testing.T) {
	cfg := &config.Config{}
	get := func() string {
		w := httptest.NewRecorder()
		New(&exportDeps{cfg: cfg}).SettingsGet(w, httptest.NewRequest(http.MethodGet, "/", nil))
		return w.Body.String()
	}
	cfg.Global.Alerting.TelegramChatID = "-1001"
	cfg.Global.Alerting.EmailSMTP = "smtp.example.com:587"
	cfg.Global.Alerting.EmailFrom = "from@example.com"
	cfg.Global.Alerting.EmailTo = "to@example.com"
	body := get()
	if !strings.Contains(body, `"global.alerting.telegram_chat_id":"-1001"`) {
		t.Fatalf("control: %s", body)
	}
	t.Log("CONTROL OK")
	for _, want := range []string{
		`"global.alerting.email_smtp_host":"smtp.example.com:587"`,
		`"global.alerting.email_from":"from@example.com"`,
		`"global.alerting.email_to":"to@example.com"`,
	} {
		t.Logf("EXPECTED: %s ACTUAL present: %v", want, strings.Contains(body, want))
		if !strings.Contains(body, want) {
			t.Errorf("settings response lacks %s", want)
		}
	}
	cfg.Global.Alerting = config.AlertingConfig{}
	if body = get(); !strings.Contains(body, `"global.alerting.email_smtp_host":""`) {
		t.Errorf("unset SMTP host is not reported as empty")
	}
}
