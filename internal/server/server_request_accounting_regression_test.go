package server

import (
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// auditVerdict prints what a scenario expected and got, and fails the test when
// they differ.
func auditVerdict(t *testing.T, id, expected, actual string) {
	t.Helper()
	t.Logf("EXPECTED: %s", expected)
	t.Logf("ACTUAL:   %s", actual)
	if expected != actual {
		t.Fatalf("%s: PROBLEM CONFIRMED", id)
	}
	t.Logf("%s: PROBLEM NOT REPRODUCED", id)
}

func auditServer(t *testing.T, d config.Domain, cacheOn bool) *Server {
	t.Helper()
	cfg := &config.Config{
		Global:  config.GlobalConfig{WorkerCount: "1", LogLevel: "error", LogFormat: "text"},
		Domains: []config.Domain{d},
	}
	if cacheOn {
		cfg.Global.Cache = config.CacheConfig{Enabled: true, MemoryLimit: config.ByteSize(8 << 20),
			DefaultTTL: 60, GraceTTL: 60, StaleWhileRevalidate: true}
	}
	s := New(cfg, logger.New("error", "text"))
	t.Cleanup(func() { s.cancel(); s.domainLogs.Close() })
	return s
}

func auditDo(s *Server, method, host, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, nil)
	req.Host = host
	req.RemoteAddr = "203.0.113.9:4000"
	req.Header.Set("User-Agent", "uwas-test")
	s.handleRequest(rec, req)
	return rec
}

// F72930: a HEAD response has no body, but the error page or PHP output its
// handler wrote (and net/http threw away) was counted as sent bytes in the
// metrics, the analytics and the access log. Bandwidth already counted 0.
func TestHeadResponseCountsNoBytes(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "a.log")
	s := auditServer(t, config.Domain{Host: "h.test", Root: t.TempDir(), Type: "static",
		SSL: config.SSLConfig{Mode: "off"}, AccessLog: config.AccessLogConfig{Path: logPath, Format: "json"}}, false)
	counted := func() (int64, int64, int64) {
		var an int64
		if snap := s.analytics.GetHost("h.test"); snap != nil {
			an = snap.BytesSent
		}
		var dom int64
		for k, v := range s.metrics.DomainStatsSnapshot()["h.test"] {
			if strings.Contains(k, "bytes") {
				dom = v
			}
		}
		return s.metrics.BytesSent.Load(), dom, an
	}
	n := int64(auditDo(s, "GET", "h.test", "/missing").Body.Len())
	if m, d, a := counted(); n == 0 || m != n || d != n || a != n {
		t.Fatalf("control: GET of %d bytes counted metrics=%d domain=%d analytics=%d", n, m, d, a)
	}
	t.Log("CONTROL OK")
	auditDo(s, "HEAD", "h.test", "/missing")
	m, d, a := counted()
	data, _ := os.ReadFile(logPath)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	auditVerdict(t, "F72930", "metrics=0 domain=0 analytics=0 log0=true",
		fmt.Sprintf("metrics=%d domain=%d analytics=%d log0=%v", m-n, d-n, a-n, strings.Contains(lines[len(lines)-1], `"bytes":0,`)))
}

// F72935: the access log line was written at the end of handleRequest, which
// cache hits, location answers and refusals never reach.
func TestDomainAccessLogRecordsEveryAnswer(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.css"), []byte("body{}"), 0o644)
	logPath := filepath.Join(t.TempDir(), "a.log")
	s := auditServer(t, config.Domain{Host: "l.test", Root: root, Type: "static",
		SSL: config.SSLConfig{Mode: "off"}, Cache: config.DomainCache{Enabled: true, TTL: 60},
		Security:  config.SecurityConfig{BlockedPaths: []string{"/secret"}},
		Locations: []config.LocationConfig{{Match: "/old", Redirect: "/new"}},
		AccessLog: config.AccessLogConfig{Path: logPath, Format: "json"}}, true)
	lines := func() int {
		data, _ := os.ReadFile(logPath)
		return strings.Count(string(data), "\n")
	}
	auditDo(s, "GET", "l.test", "/a.css")
	if lines() != 1 {
		t.Fatalf("control: a cache miss logged %d lines, want 1", lines())
	}
	t.Log("CONTROL OK")
	hit := auditDo(s, "GET", "l.test", "/a.css")
	afterHit := lines()
	loc := auditDo(s, "GET", "l.test", "/old")
	afterLoc := lines()
	blocked := auditDo(s, "GET", "l.test", "/secret")
	auditVerdict(t, "F72935", "hit=HIT:2 redirect=301:3 blocked=403:4", fmt.Sprintf("hit=%s:%d redirect=%d:%d blocked=%d:%d",
		hit.Header().Get("X-Cache"), afterHit, loc.Code, afterLoc, blocked.Code, lines()))
}

// F72936: php.fpm_address takes "tcp://host:port" (SPECIFICATION.md) and the
// FastCGI client dials it, but the reachability check dialled "//host:port" and
// called a live pool down, so the domain was moved off it.
func TestIsAddrReachableURLForms(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sock := filepath.Join(t.TempDir(), "f.sock")
	ul, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ul.Close()
	addr := ln.Addr().String()
	if !isAddrReachable("tcp:"+addr) || !isAddrReachable(addr) || !isAddrReachable("unix:"+sock) ||
		isAddrReachable("unix:"+sock+".none") || isAddrReachable("tcp://127.0.0.1:1") {
		t.Fatal("control: a plain address form was misjudged")
	}
	t.Log("CONTROL OK")
	// The effect on a reload: the operator's reachable pool must win over the
	// shared address assigned earlier.
	domains := []config.Domain{{Host: "p.test", Type: "php", PHP: config.PHPConfig{FPMAddress: "tcp://" + addr}}}
	keepAssignedPHPAddrs(auditPHP{{Domain: "p.test", ListenAddr: "unix:/run/other.sock"}}, domains, isAddrReachable)
	auditVerdict(t, "F72936", "tcp=true unix=true kept=tcp://"+addr, fmt.Sprintf("tcp=%v unix=%v kept=%s",
		isAddrReachable("tcp://"+addr), isAddrReachable("unix://"+sock), domains[0].PHP.FPMAddress))
}

type auditPHP []phpmanager.DomainPHP

func (p auditPHP) GetDomainInstances() []phpmanager.DomainPHP { return p }

// F72901: an [R=4xx/5xx] rule answers with that status, in the YAML rewrites and
// in .htaccess; every such rule was answered 403.
func TestRewriteErrorStatusIsAnswered(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	os.WriteFile(filepath.Join(root, ".htaccess"), []byte("RewriteEngine On\nRewriteRule ^h404 - [R=404]\n"+
		"RewriteRule ^h503 - [R=503,L]\nRewriteRule ^h410 - [R=410]\nRewriteRule ^hF - [F]\nRewriteRule ^hG - [G]\n"), 0o644)
	os.WriteFile(filepath.Join(root, "sub", ".htaccess"), []byte("RewriteEngine On\nRewriteRule ^s404 - [R=404]\n"), 0o644)
	s := auditServer(t, config.Domain{Host: "r.test", Root: root, Type: "static", SSL: config.SSLConfig{Mode: "off"},
		Htaccess: config.HtaccessConfig{Mode: "import"},
		Rewrites: []config.RewriteRule{
			{Match: "^/y404", To: "-", Flags: []string{"R=404"}}, {Match: "^/y451", To: "-", Flags: []string{"R=451"}},
			{Match: "^/yF", To: "-", Flags: []string{"F"}}, {Match: "^/yG", To: "-", Flags: []string{"G"}},
		}}, false)
	code := func(p string) int { return auditDo(s, "GET", "r.test", p).Code }
	if code("/yF") != 403 || code("/yG") != 410 || code("/hF") != 403 || code("/hG") != 410 || code("/h410") != 410 {
		t.Fatal("control: [F] and [G] must answer 403 and 410")
	}
	t.Log("CONTROL OK")
	// The path must exist as a rule, not as a missing file: 503 and 451 tell them apart.
	auditVerdict(t, "F72901", "404 451 404 503 404", fmt.Sprint(code("/y404"), code("/y451"), code("/h404"), code("/h503"), code("/sub/s404")))
}
