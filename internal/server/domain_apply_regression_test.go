package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/testport"
)

// gateHandler parks the first log record containing match until open is closed.
type gateHandler struct {
	match  string
	once   *sync.Once
	parked chan struct{}
	open   chan struct{}
}

func (g gateHandler) Enabled(context.Context, slog.Level) bool { return true }
func (g gateHandler) WithAttrs([]slog.Attr) slog.Handler       { return g }
func (g gateHandler) WithGroup(string) slog.Handler            { return g }
func (g gateHandler) Handle(_ context.Context, r slog.Record) error {
	if strings.Contains(r.Message, g.match) {
		g.once.Do(func() { close(g.parked); <-g.open })
	}
	return nil
}

// F72929: two overlapping domain changes each copied the domain list and applied
// it without any order between them. The change that copied first could finish
// last and put the older list back: here, a domain's new IP block is lost.
//
// The first change is parked in the middle of its apply, on the warning for an
// unknown rate_limit.by, while the second one runs.
func TestOverlappingDomainChangesApplyLatestList(t *testing.T) {
	for _, second := range []string{"domain change", "reload"} {
		t.Run(second, func(t *testing.T) {
			gate := gateHandler{match: "rate_limit.by", once: &sync.Once{}, parked: make(chan struct{}), open: make(chan struct{})}
			log := logger.New("error", "text")
			log.Logger = slog.New(gate)
			s, base, cfgPath, yaml, _ := adminTestServer(t, log)
			root := s.config.Global.WebRoot
			s.cfgMu().Lock()
			s.config.Domains[0].Security.RateLimit = config.RateLimitConfig{Requests: 1000, By: "odd"}
			s.cfgMu().Unlock()

			first := make(chan int, 1)
			go func() { first <- sharedLockAdd(base, "b.test", root) }()
			sharedLockWait(t, gate.parked, "first change reaching the gate")
			if s.ipACLGuardFor("a.test") != nil {
				t.Fatal("control: a.test must start without an IP block")
			}
			t.Log("CONTROL OK")

			done := make(chan int, 1)
			if second == "reload" {
				blocked := strings.Replace(yaml, "type: static\n", "type: static\n    security:\n      ip_blacklist: [\"198.51.100.0/24\"]\n", 1)
				if err := os.WriteFile(cfgPath, []byte(blocked), 0o600); err != nil {
					t.Fatal(err)
				}
				go func() {
					if s.reload() != nil {
						done <- -1
						return
					}
					done <- 0
				}()
			} else {
				s.cfgMu().Lock()
				s.config.Domains[0].Security = config.SecurityConfig{IPBlacklist: []string{"198.51.100.0/24"}}
				s.cfgMu().Unlock()
				go func() { done <- sharedLockAdd(base, "c.test", root) }()
			}
			// Unserialized, the second change completes here. Serialized, it
			// waits for the first, so the gate opens after a bounded wait.
			result := -2
			select {
			case result = <-done:
			case <-time.After(3 * time.Second):
			}
			close(gate.open)
			sharedLockWait(t, first, "first change")
			if result == -2 {
				result = sharedLockWait(t, done, "second change")
			}
			if result < 0 {
				t.Fatalf("second change failed: %d", result)
			}
			// The first change persists its config after applying it, so it may win
			// over the file the reload was to read: what runs must match the live
			// config whichever that is.
			s.cfgMu().RLock()
			configured := len(s.config.Domains[0].Security.IPBlacklist) > 0
			s.cfgMu().RUnlock()
			if second == "domain change" && !configured {
				t.Fatal("control: the second change is not in the live config")
			}
			enforced := s.ipACLGuardFor("a.test") != nil
			t.Logf("configured=%v enforced=%v", configured, enforced)
			auditVerdict(t, "F72929", "guards match the config: true", fmt.Sprintf("guards match the config: %v", configured == enforced))
		})
	}
}

// renewalLoops counts the running renewal loops. Without -race the compiler
// inlines StartRenewal, and the loop's frame is named after its caller:
// "server.(*Server).startRenewal.func1.(*Manager).StartRenewal.1(".
func renewalLoops() int {
	return strings.Count(sharedLockStacks(), "(*Manager).StartRenewal.")
}

func renewalRunning() bool { return renewalLoops() > 0 }

// adminTestServer runs the admin API and no SSL domain; acmeHits counts requests to its CA.
func adminTestServer(t *testing.T, log *logger.Logger) (s *Server, base, cfgPath, yaml string, acmeHits *atomic.Int64) {
	t.Helper()
	acmeHits = new(atomic.Int64)
	ca := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		acmeHits.Add(1)
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	t.Cleanup(ca.Close)
	dir := t.TempDir()
	cfgPath = filepath.Join(dir, "uwas.yaml")
	addr := testport.FreeAddr(t)
	yaml = fmt.Sprintf("global:\n  worker_count: \"1\"\n  log_level: error\n  log_format: text\n  https_listen: %q\n"+
		"  web_root: %s\n  acme:\n    email: a@ssl.test\n    ca_url: %s/directory\n    storage: %s\n"+
		"  admin:\n    enabled: true\n    listen: %q\ndomains:\n  - host: a.test\n    type: static\n    root: %s\n    ssl:\n      mode: \"off\"\n",
		testport.FreeAddr(t), dir, ca.URL, filepath.Join(dir, "certs"), addr, dir)
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s = New(cfg, log)
	s.SetConfigPath(cfgPath)
	go s.admin.Start()
	for i := 0; i < 1000 && s.admin.HTTPServer() == nil; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	t.Cleanup(func() {
		s.cancel()
		if srv := s.admin.HTTPServer(); srv != nil {
			srv.Close()
		}
		s.httpsMu.Lock()
		if s.httpsSrv != nil {
			s.httpsSrv.Close()
		}
		s.httpsMu.Unlock()
		s.wg.Wait()
		for i := 0; i < 1000 && renewalRunning(); i++ {
			time.Sleep(5 * time.Millisecond)
		}
	})
	return s, "http://" + addr, cfgPath, yaml, acmeHits
}

// sslState waits up to 5s for all three parts of TLS service to be up.
func sslState(s *Server, acmeHits *atomic.Int64) (https, obtain, renewal bool) {
	for i := 0; i < 500; i++ {
		https, obtain, renewal = s.hasHTTPS(), acmeHits.Load() > 0, renewalRunning()
		if https && obtain && renewal {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	return
}

// F72933: the certificate renewal loop was started only by Start, and only when
// a domain had SSL then. A server whose first SSL domain was added while it ran
// got its certificate and never renewed it.
func TestFirstSSLDomainAddedAtRuntimeStartsRenewal(t *testing.T) {
	s, base, _, _, hits := adminTestServer(t, logger.New("error", "text"))
	if s.hasHTTPS() || renewalRunning() {
		t.Fatal("control: no TLS service before the first SSL domain")
	}
	t.Log("CONTROL OK")
	s.cfgMu().Lock()
	s.config.Domains = append(s.config.Domains, config.Domain{Host: "ssl.test", Type: "static",
		Root: s.config.Global.WebRoot, SSL: config.SSLConfig{Mode: "auto"}})
	s.cfgMu().Unlock()
	if code := sharedLockAdd(base, "b.test", s.config.Global.WebRoot); code != http.StatusCreated {
		t.Fatalf("control: add domain = %d", code)
	}
	https, obtain, renewal := sslState(s, hits)
	auditVerdict(t, "F72933", "https=true obtain=true renewal=true", fmt.Sprintf("https=%v obtain=%v renewal=%v", https, obtain, renewal))

	// Later changes do not start a second loop.
	if code := sharedLockAdd(base, "c.test", s.config.Global.WebRoot); code != http.StatusCreated {
		t.Fatalf("second add = %d", code)
	}
	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	if n := renewalLoops(); n != 1 {
		t.Errorf("renewal loops = %d, want 1", n)
	}
}

// F72934: a reload that brought in an SSL domain asked for no certificate, and
// opened no HTTPS listener when it was the first one. The same change made
// through the domain API did both.
func TestReloadWithNewSSLDomainStartsTLS(t *testing.T) {
	s, _, cfgPath, yaml, hits := adminTestServer(t, logger.New("error", "text"))
	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	if s.hasHTTPS() || hits.Load() != 0 {
		t.Fatal("control: a reload without SSL domains must not start TLS")
	}
	t.Log("CONTROL OK")
	withSSL := yaml + "  - host: ssl.test\n    type: static\n    root: " + filepath.Dir(cfgPath) + "\n    ssl:\n      mode: auto\n"
	if err := os.WriteFile(cfgPath, []byte(withSSL), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	https, obtain, renewal := sslState(s, hits)
	auditVerdict(t, "F72934", "https=true obtain=true renewal=true", fmt.Sprintf("https=%v obtain=%v renewal=%v", https, obtain, renewal))
}
