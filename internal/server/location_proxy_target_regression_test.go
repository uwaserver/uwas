package server

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/middleware"
)

func f73390Site(t *testing.T, d config.Domain) *httptest.Server {
	t.Helper()
	d.Host, d.SSL = "l.test", config.SSLConfig{Mode: "off"}
	if d.Type == "" {
		d.Type, d.Root = "static", t.TempDir()
	}
	s := newDispatchTestServer(t, []config.Domain{d})
	srv := httptest.NewServer(middleware.SecurityHeaders()(http.HandlerFunc(s.handleRequest)))
	t.Cleanup(srv.Close)
	return srv
}

func f73390Get(t *testing.T, srv *httptest.Server, path string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+path, nil)
	req.Host = "l.test"
	req.Header.Set("User-Agent", "uwas-test")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// F73390: a missing file below a location's own root answered Go's plain
// "404 page not found" instead of the site's error page.
func TestLocationRootMissingFileUsesSiteErrorPage(t *testing.T) {
	root, locRoot := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "404.html"), []byte("SITE 404"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locRoot, "a.txt"), []byte("file a"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := f73390Site(t, config.Domain{Type: "static", Root: root,
		ErrorPages: map[int]string{404: "404.html"},
		Locations:  []config.LocationConfig{{Match: "/files/", Root: locRoot}}})
	if _, body := f73390Get(t, srv, "/files/a.txt"); body != "file a" {
		t.Fatalf("control: %q", body)
	}
	if _, body := f73390Get(t, srv, "/missing"); !strings.Contains(body, "SITE 404") {
		t.Fatalf("control, main root: %q", body)
	}
	t.Log("CONTROL OK")
	for _, path := range []string{"/files/missing.txt", "/files/no/dir.txt"} {
		resp, body := f73390Get(t, srv, path)
		if resp.StatusCode != 404 || !strings.Contains(body, "SITE 404") {
			t.Errorf("%s: EXPECTED: 404 with the site's page\nACTUAL: %d %q\nPROBLEM CONFIRMED", path, resp.StatusCode, body)
		}
	}
}

// f73391Backend answers the path it was asked for, and echoes after a 101.
func f73391Backend(t *testing.T) *httptest.Server {
	t.Helper()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "" {
			io.WriteString(w, "plain "+r.URL.RequestURI())
			return
		}
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nX-Path: "+r.URL.RequestURI()+"\r\n\r\n")
		line, _ := rw.ReadString('\n')
		io.WriteString(c, "echo "+line)
	}))
	t.Cleanup(b.Close)
	return b
}

func f73391Upgrade(t *testing.T, srv *httptest.Server, path string) (status int, backendPath, echo string) {
	t.Helper()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: l.test\r\nUser-Agent: uwas-test\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode == 101 {
		io.WriteString(c, "hello\n")
		echo, _ = br.ReadString('\n')
	}
	return resp.StatusCode, resp.Header.Get("X-Path"), echo
}

// F73391: a WebSocket handshake through a location's proxy_pass lost its
// Upgrade header, so the backend saw a plain request.
func TestLocationProxyTunnelsWebSocket(t *testing.T) {
	b := f73391Backend(t)
	srv := f73390Site(t, config.Domain{Locations: []config.LocationConfig{
		{Match: "/ws", ProxyPass: b.URL, StripPrefix: true},
		{Match: "/keep/", ProxyPass: b.URL},
		{Match: "/base/", ProxyPass: b.URL + "/app", StripPrefix: true},
		{Match: "/down/", ProxyPass: "http://127.0.0.1:1"},
	}})
	if _, body := f73390Get(t, srv, "/ws/chat?x=1"); body != "plain /chat?x=1" {
		t.Fatalf("control: %q", body)
	}
	t.Log("CONTROL OK")
	for path, want := range map[string]string{
		"/ws/chat?t=a%20b": "/chat?t=a%20b", "/keep/a%2Fb": "/keep/a%2Fb", "/base/s": "/app/s",
	} {
		status, got, echo := f73391Upgrade(t, srv, path)
		if status != 101 || got != want || echo != "echo hello\n" {
			t.Errorf("%s: EXPECTED: 101, backend path %s, echo\nACTUAL: %d %q %q\nPROBLEM CONFIRMED", path, want, status, got, echo)
		}
	}
	if status, _, _ := f73391Upgrade(t, srv, "/down/x"); status != http.StatusBadGateway {
		t.Errorf("backend down: %d, want 502", status)
	}
}

// F73392, F73393, F73394: targets a domain upstream accepts (ws://, no scheme,
// a trailing slash) work for a location too.
func TestLocationProxyTargetForms(t *testing.T) {
	b := f73391Backend(t)
	addr := strings.TrimPrefix(b.URL, "http://")
	srv := f73390Site(t, config.Domain{Locations: []config.LocationConfig{
		{Match: "/plain/", ProxyPass: b.URL},
		{Match: "/ws/", ProxyPass: "ws://" + addr},
		{Match: "/bare/", ProxyPass: addr},
		{Match: "/slash/", ProxyPass: b.URL + "/"},
		{Match: "/strip/", ProxyPass: b.URL + "/app/", StripPrefix: true},
	}})
	if _, body := f73390Get(t, srv, "/plain/x"); body != "plain /plain/x" {
		t.Fatalf("control: %q", body)
	}
	t.Log("CONTROL OK")
	for path, want := range map[string]string{
		"/ws/x": "plain /ws/x", "/bare/x": "plain /bare/x", "/slash/x": "plain /slash/x", "/strip/x": "plain /app/x",
	} {
		if resp, body := f73390Get(t, srv, path); body != want {
			t.Errorf("%s: EXPECTED: %q\nACTUAL: %d %.80q\nPROBLEM CONFIRMED", path, want, resp.StatusCode, body)
		}
	}
}

// F73395: proxy.insecure_skip_verify did not reach a location's https target.
func TestLocationProxyHonoursInsecureSkipVerify(t *testing.T) {
	b := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "tls ok") }))
	t.Cleanup(b.Close)
	loc := []config.LocationConfig{{Match: "/api/", ProxyPass: b.URL}}
	if resp, _ := f73390Get(t, f73390Site(t, config.Domain{Locations: loc}), "/api/x"); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("control: an unverifiable certificate must be refused by default, got %d", resp.StatusCode)
	}
	t.Log("CONTROL OK")
	srv := f73390Site(t, config.Domain{Locations: loc, Proxy: config.ProxyConfig{InsecureSkipVerify: true}})
	if resp, body := f73390Get(t, srv, "/api/x"); body != "tls ok" {
		t.Errorf("EXPECTED: 200 \"tls ok\"\nACTUAL: %d %.60q\nPROBLEM CONFIRMED", resp.StatusCode, body)
	}
}

// F73396: a security header PHP sends was added next to UWAS's default, and a
// browser refuses to frame a page with two different X-Frame-Options.
func TestPHPSecurityHeadersReplaceDefaults(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.php"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "ALLOWALL")
		w.Header().Set("Permissions-Policy", "camera=(self)")
		w.Header().Add("Set-Cookie", "a=1")
		w.Header().Add("Set-Cookie", "b=2")
		io.WriteString(w, "scheme="+fcgi.ProcessEnv(r)["REQUEST_SCHEME"]+" addr="+fcgi.ProcessEnv(r)["SERVER_ADDR"])
	}))
	d := config.Domain{Type: "php", Root: root, PHP: config.PHPConfig{FPMAddress: ln.Addr().String()}}
	resp, body := f73390Get(t, f73390Site(t, d), "/index.php")
	if resp.StatusCode != 200 || resp.Header.Get("X-Content-Type-Options") != "nosniff" || len(resp.Header.Values("Set-Cookie")) != 2 {
		t.Fatalf("control: %d %v", resp.StatusCode, resp.Header)
	}
	t.Log("CONTROL OK")
	for name, want := range map[string]string{"X-Frame-Options": "ALLOWALL", "Permissions-Policy": "camera=(self)"} {
		if got := resp.Header.Values(name); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: EXPECTED: [%s]\nACTUAL: %q\nPROBLEM CONFIRMED", name, want, got)
		}
	}
	// F73397: nginx and Apache both hand these to PHP.
	if body != "scheme=http addr=127.0.0.1" {
		t.Errorf("EXPECTED: scheme=http addr=127.0.0.1\nACTUAL: %q\nPROBLEM CONFIRMED", body)
	}
	// What the operator configured is not replaced.
	d.Headers.Add = map[string]string{"X-Frame-Options": "DENY"}
	resp, _ = f73390Get(t, f73390Site(t, d), "/index.php")
	if got := resp.Header.Values("X-Frame-Options"); !slices.Contains(got, "DENY") {
		t.Errorf("operator header lost: %q", got)
	}
}
