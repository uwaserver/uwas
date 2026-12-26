package domain

// Regression tests for F72780 and F72781, over a Deps that keeps a real
// config.Config and writes it to a YAML file config.Load reads back.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/cronjob"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
	"github.com/uwaserver/uwas/internal/webhook"
	"gopkg.in/yaml.v3"
)

type addAliasDeps struct {
	mu   sync.RWMutex
	cfg  *config.Config
	web  string
	file string
	php  *phpmanager.Manager
}

func newAddAliasDeps(t *testing.T, domains ...config.Domain) *addAliasDeps {
	t.Helper()
	d := &addAliasDeps{web: t.TempDir(), file: filepath.Join(t.TempDir(), "uwas.yaml")}
	d.cfg = &config.Config{Domains: domains}
	d.cfg.Global.WebRoot = d.web
	d.php = phpmanager.New(logger.New("error", "text"))
	t.Cleanup(d.php.StopAll)
	d.php.SetInstallationsForTesting([]phpmanager.PHPInstall{{Version: "8.4.19", Binary: "/nonexistent/php-cgi8.4", SAPI: "cgi-fcgi"}})
	return d
}

func (d *addAliasDeps) RequirePermission(http.ResponseWriter, *http.Request, auth.Permission) bool {
	return true
}
func (d *addAliasDeps) RequirePin(http.ResponseWriter, *http.Request) bool { return true }
func (d *addAliasDeps) ConfigDomains() []config.Domain {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return append([]config.Domain(nil), d.cfg.Domains...)
}
func (d *addAliasDeps) WebRoot() string                                   { return d.web }
func (d *addAliasDeps) DomainsDir() string                                { return "" }
func (d *addAliasDeps) ConfigPath() string                                { return d.file }
func (d *addAliasDeps) LockConfig()                                       { d.mu.Lock() }
func (d *addAliasDeps) UnlockConfig()                                     { d.mu.Unlock() }
func (d *addAliasDeps) ConfigPtr() *config.Config                         { return d.cfg }
func (d *addAliasDeps) PersistConfig() error                              { return d.NotifyDomainChangeErr() }
func (d *addAliasDeps) DomainFilePath(string) (string, error)             { return "", os.ErrInvalid }
func (d *addAliasDeps) RemoveDomainFile(string)                           {}
func (d *addAliasDeps) AtomicWriteFile(string, []byte, os.FileMode) error { return os.ErrInvalid }
func (d *addAliasDeps) PHPManager() *phpmanager.Manager                   { return d.php }
func (d *addAliasDeps) CronMonitor() *cronjob.Monitor                     { return nil }
func (d *addAliasDeps) CachePurgeByTag(string) int                        { return 0 }
func (d *addAliasDeps) UnknownHostAvailable() bool                        { return true }
func (d *addAliasDeps) UnknownHostList() []any                            { return nil }
func (d *addAliasDeps) UnknownHostBlock(string)                           {}
func (d *addAliasDeps) UnknownHostUnblock(string)                         {}
func (d *addAliasDeps) UnknownHostDismiss(string)                         {}
func (d *addAliasDeps) WebhookFire(webhook.EventType, map[string]any)     {}
func (d *addAliasDeps) LogInfo(string, ...any)                            {}
func (d *addAliasDeps) LogWarn(string, ...any)                            {}
func (d *addAliasDeps) LogError(string, ...any)                           {}
func (d *addAliasDeps) RecordAudit(*http.Request, string, string, bool)   {}
func (d *addAliasDeps) NotifyDomainChange()                               { _ = d.NotifyDomainChangeErr() }
func (d *addAliasDeps) Reload() error                                     { return nil }
func (d *addAliasDeps) UserFromContext(*http.Request) (*auth.User, bool)  { return nil, false }
func (d *addAliasDeps) CanManageDomain(*auth.User, string) bool           { return true }
func (d *addAliasDeps) NotifyDomainChangeErr() error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	b, err := yaml.Marshal(d.cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(d.file, b, 0o600)
}

func (d *addAliasDeps) post(h http.HandlerFunc, host, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.SetPathValue("host", host)
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

// restart is what the next start does with the persisted config.
func (d *addAliasDeps) restart() error { _, err := config.Load(d.file); return err }

func (d *addAliasDeps) assigned(host string) bool {
	for _, i := range d.php.GetDomainInstances() {
		if i.Domain == host {
			return true
		}
	}
	return false
}

func staticSite(host string) config.Domain {
	return config.Domain{Host: host, Type: "static", Root: "/var/www/" + host, SSL: config.SSLConfig{Mode: "off"}}
}

// F72780: a redirect_code the config loader refuses was stored and persisted,
// so the next start failed on it.
func TestUnknownAliasRefusesRedirectCodeLoaderRejects(t *testing.T) {
	for _, tt := range []struct {
		body string
		want int
	}{
		{`{"domain":"shop.example"}`, http.StatusOK},
		{`{"domain":"shop.example","redirect_code":302}`, http.StatusOK},
		{`{"domain":"shop.example","redirect_code":308}`, http.StatusOK},
		{`{"domain":"shop.example","redirect_code":303}`, http.StatusBadRequest},
		{`{"domain":"shop.example","redirect_code":-1}`, http.StatusBadRequest},
	} {
		d := newAddAliasDeps(t, staticSite("shop.example"))
		if err := d.PersistConfig(); err != nil {
			t.Fatal(err)
		}
		if w := d.post(New(d).UnknownAlias, "old.example", tt.body); w.Code != tt.want {
			t.Errorf("%s: status %d, want %d", tt.body, w.Code, tt.want)
		}
		if err := d.restart(); err != nil {
			t.Errorf("%s: persisted config no longer loads: %v", tt.body, err)
		}
	}
}

// F72781: an Add rejected as a duplicate had already created the web root,
// started a PHP worker and reset the pool choice of the domain that owns the
// hostname.
func TestAddDuplicateLeavesExistingDomainAlone(t *testing.T) {
	d := newAddAliasDeps(t)
	h := New(d)
	root := filepath.Join(d.web, "live.example", "public_html")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	live := staticSite("live.example")
	live.Root = root
	d.cfg.Domains = append(d.cfg.Domains, live)
	if w := d.post(h.Add, "", `{"host":"php.example","type":"php","ssl":{"mode":"off"}}`); w.Code != http.StatusCreated {
		t.Fatalf("add php.example: %d %s", w.Code, w.Body)
	}
	if !d.assigned("php.example") {
		t.Fatal("a new php domain got no worker")
	}
	for _, dom := range d.ConfigDomains() {
		if dom.Host == "php.example" && (dom.PHP.FPMAddress == "" || dom.PHP.Version != "8.4.19") {
			t.Errorf("stored php = %q %q, want the assigned address and 8.4.19", dom.PHP.FPMAddress, dom.PHP.Version)
		}
	}
	d.php.SetDomainPool("php.example", true)

	for _, host := range []string{"live.example", "php.example"} {
		if w := d.post(h.Add, "", `{"host":"`+host+`","type":"php","ssl":{"mode":"off"}}`); w.Code != http.StatusConflict {
			t.Errorf("duplicate %s: status %d, want 409", host, w.Code)
		}
	}
	if d.assigned("live.example") {
		t.Error("rejected Add left a PHP worker on the static site")
	}
	if _, err := os.Stat(filepath.Join(root, "index.html")); !os.IsNotExist(err) {
		t.Errorf("rejected Add wrote index.html into the live docroot (stat: %v)", err)
	}
	if !d.php.DomainPoolDedicated("php.example") {
		t.Error("rejected Add reset the live domain's dedicated pool")
	}
}
