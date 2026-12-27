package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73190: the preflight of a request to a location with its own proxy_pass,
// root or redirect was answered, but the answer itself left before the CORS
// guard and carried no Access-Control-Allow-Origin, so the browser refused it.
func TestLocationAnswersCarryCORSHeaders(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/own/x" {
			w.Header().Set("Access-Control-Allow-Origin", "https://upstream.example")
			w.Header().Set("Vary", "Origin")
		}
		io.WriteString(w, "ok")
	}))
	defer up.Close()
	root, files := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(files, "f.txt"), []byte("f"), 0o644)
	auth := &config.BasicAuthConfig{Enabled: true, Users: map[string]string{"a": "pw"}}
	s := auditServer(t, config.Domain{Host: "c.test", Root: root, Type: "static", SSL: config.SSLConfig{Mode: "off"},
		CORS:  config.CORSConfig{Enabled: true, AllowedOrigins: []string{"https://app.example"}},
		Proxy: config.ProxyConfig{AllowPrivateUpstreams: true},
		Locations: []config.LocationConfig{
			{Match: "/api/", ProxyPass: up.URL}, {Match: "/own/", ProxyPass: up.URL},
			{Match: "/files/", Root: files}, {Match: "/old/", Redirect: "https://new.example/"},
			{Match: "/locked/", Root: files, BasicAuth: auth},
			{Match: "/a.txt", Headers: map[string]string{"X-Loc": "1"}},
		}}, false)
	get := func(path, origin string) string {
		r := httptest.NewRequest("GET", path, nil)
		r.Host, r.RemoteAddr = "c.test", "203.0.113.9:4000"
		r.Header.Set("User-Agent", "uwas-test")
		r.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		s.handleRequest(rec, r)
		vary := 0
		for _, v := range rec.Header().Values("Vary") {
			if v == "Origin" {
				vary++
			}
		}
		return fmt.Sprintf("%d %v vary=%d", rec.Code, rec.Header().Values("Access-Control-Allow-Origin"), vary)
	}
	const app, ok = "https://app.example", " [https://app.example] vary=1"
	if got := get("/a.txt", app); got != "200"+ok {
		t.Fatalf("control: a path without its own answer: %s", got)
	}
	if got := get("/own/x", app); got != "200 [https://upstream.example] vary=1" {
		t.Fatalf("control: the upstream's own policy wins: %s", got)
	}
	if got := get("/locked/f.txt", app)[:3]; got != "401" {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	auditVerdict(t, "F73190", "200"+ok+" | 200"+ok+" | 301"+ok+" | 200 [] vary=1",
		get("/api/x", app)+" | "+get("/files/f.txt", app)+" | "+get("/old/x", app)+" | "+get("/api/x", "https://evil.example"))
}
