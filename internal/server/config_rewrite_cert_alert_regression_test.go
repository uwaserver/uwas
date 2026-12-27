package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73260: a rule in the domain's rewrites: with [S=N] was given [L] too, so it
// ended the rules instead of skipping N of them (docs/SPECIFICATION.md 6.1:
// "[S=N] — skip N rules"). A chain whose second rule does not match sent the
// rewritten path through all rules again, up to ten times.
func TestConfigRewriteSkipAndChainRunOnce(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"plain.txt", "after.txt", "loop/a/f.txt"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := config.Domain{Host: "s.test", Type: "static", Root: root, SSL: config.SSLConfig{Mode: "off"},
		Rewrites: []config.RewriteRule{
			{Match: "^/plain$", To: "/plain.txt"},
			{Match: "^/skip$", To: "-", Flags: []string{"S=1"}},
			{Match: "^/(skip|noskip)$", To: "/missing"},
			{Match: "^/skip$", To: "/after.txt"},
			{Match: "^/loop/(.*)$", To: "/loop/a/$1", Flags: []string{"C"}},
			{Match: "^/nomatch$", To: "-"},
		}}
	s := New(&config.Config{
		Global:  config.GlobalConfig{WorkerCount: "1", LogLevel: "error", LogFormat: "text"},
		Domains: []config.Domain{d},
	}, logger.New("error", "text"))
	t.Cleanup(func() { s.cancel() })
	check := func(when string) {
		get := func(path string) string {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("GET", path, nil)
			req.Host = "s.test"
			s.handleRequest(rec, req)
			return rec.Body.String()
		}
		if got := get("/plain"); got != "plain.txt" {
			t.Fatalf("%s control: %q", when, got)
		}
		t.Log("CONTROL OK")
		if got := get("/skip"); got != "after.txt" {
			t.Errorf("%s S=1: EXPECTED: %q ACTUAL: %q PROBLEM CONFIRMED", when, "after.txt", got)
		}
		if got := get("/loop/f.txt"); got != "loop/a/f.txt" {
			t.Errorf("%s chain: EXPECTED: %q ACTUAL: %q PROBLEM CONFIRMED", when, "loop/a/f.txt", got)
		}
	}
	check("start")
	s.rebuildDomainRouting([]config.Domain{d}, nil)
	check("reload")
}

// F73261: the alert for a certificate that has expired read "certificate
// expires in -2 days".
func TestCertExpiryAlertOfExpiredCertificate(t *testing.T) {
	s := New(&config.Config{Global: config.GlobalConfig{WorkerCount: "1", LogLevel: "error", LogFormat: "text",
		Alerting: config.AlertingConfig{Enabled: true}}}, logger.New("error", "text"))
	t.Cleanup(func() { s.cancel() })
	f := reflect.ValueOf(s.tlsMgr).Elem().FieldByName("onCertExpiry")
	fire := *(*func(string, int))(unsafe.Pointer(f.UnsafeAddr()))
	msg := func(days int) string {
		fire("a.test", days)
		return s.alerter.Alerts()[0].Message
	}
	if got := msg(5); !strings.Contains(got, "expires in 5 days") {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK")
	for days, want := range map[int]string{-2: "certificate has expired", -1: "certificate has expired", 0: "expires in less than a day", 1: "expires in 1 day,"} {
		if got := msg(days); !strings.Contains(got, want) {
			t.Errorf("EXPECTED: %q ACTUAL: %q PROBLEM CONFIRMED", want, got)
		}
	}
}
