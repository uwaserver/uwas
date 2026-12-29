package server

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/config"
)

// TestLocationAppHelper is the app of the test below, run as its own process.
func TestLocationAppHelper(t *testing.T) {
	if os.Getenv("F73524_APP") != "1" {
		t.Skip("helper process")
	}
	_ = http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/go") {
			w.Header().Set("Location", "http://"+r.Host+"/api/there")
			w.WriteHeader(http.StatusFound)
			return
		}
		fmt.Fprintf(w, "app path=%s query=%s", r.URL.Path, r.URL.RawQuery)
	}))
}

func f73524Port(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// F73524: a location's `proxy_pass: apps://<name>` was loaded and answered 403.
func TestLocationProxiesToApp(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("SITE"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newDispatchTestServer(t, []config.Domain{{Host: "l.test", Type: "static", Root: root,
		SSL: config.SSLConfig{Mode: "off"},
		Locations: []config.LocationConfig{
			{Match: "/api/", ProxyPass: "apps://web"},
			{Match: "/strip/", ProxyPass: "APPS://web/", StripPrefix: true},
			{Match: "/based/", ProxyPass: "apps://web/v1", StripPrefix: true},
			{Match: "/none/", ProxyPass: "apps://nobody"},
			{Match: "/empty/", ProxyPass: "apps://"},
		}}})
	mgr := apps.NewManager(apps.NewStore(filepath.Join(t.TempDir(), "apps.d")), nil)
	s.appsMgr = mgr
	t.Cleanup(mgr.StopAll)
	srv := httptest.NewServer(http.HandlerFunc(s.handleRequest))
	t.Cleanup(srv.Close)

	first := f73524Port(t)
	run := func(port int) {
		t.Helper()
		if err := mgr.Register(&apps.App{Name: "web", Runtime: apps.RuntimeCustom, Port: port, WorkDir: t.TempDir(),
			Command: os.Args[0] + " -test.run=^TestLocationAppHelper$",
			Env:     apps.EnvFromMap(map[string]string{"F73524_APP": "1"})}); err != nil {
			t.Fatal(err)
		}
		if err := mgr.Start("web"); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/up", port))
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if strings.HasPrefix(string(b), "app path=/up") {
					return
				}
			}
			if time.Now().After(end) {
				t.Fatalf("control: the app never answered on %d: %v", port, err)
			}
		}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		req.Host = "l.test"
		req.Header.Set("User-Agent", "uwas-test")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}

	run(first)
	if _, body := get("/"); body != "SITE" {
		t.Fatalf("control: the site itself answered %q", body)
	}
	for path, want := range map[string]string{
		"/api/users?a=1": "app path=/api/users query=a=1",
		"/strip/users":   "app path=/users query=",
		"/based/users":   "app path=/v1/users query=",
	} {
		if resp, body := get(path); resp.StatusCode != 200 || body != want {
			t.Errorf("%s: %d %.80q, want 200 %q", path, resp.StatusCode, body, want)
		}
	}
	if resp, _ := get("/api/go"); resp.Header.Get("Location") != "http://l.test/api/there" {
		t.Errorf("app redirect: Location = %q, want the visitor's host", resp.Header.Get("Location"))
	}
	for _, path := range []string{"/none/x", "/empty/x"} {
		if resp, _ := get(path); resp.StatusCode != http.StatusBadGateway {
			t.Errorf("%s: %d, want 502", path, resp.StatusCode)
		}
	}

	if err := mgr.Stop("web"); err != nil {
		t.Fatal(err)
	}
	if resp, _ := get("/api/users"); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("stopped app: %d, want 502", resp.StatusCode)
	}
	second := f73524Port(t)
	for second == first {
		second = f73524Port(t)
	}
	if err := mgr.Unregister("web"); err != nil {
		t.Fatal(err)
	}
	run(second)
	if resp, body := get("/api/users"); body != "app path=/api/users query=" {
		t.Errorf("app moved to another port: %d %.80q", resp.StatusCode, body)
	}
}
