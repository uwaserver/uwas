package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F72986: If-None-Match turned a cached 404 or 301 into a 304, telling the
// client that its copy of the page is still good. RFC 9110 section 13.2.1
// ignores preconditions unless the answer without them would be a 2xx.
func TestConditionalRequestOnlyAppliesToCached200(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		switch r.URL.Path {
		case "/404":
			w.WriteHeader(404)
		case "/301":
			w.Header().Set("Location", "/new")
			w.WriteHeader(301)
		}
		io.WriteString(w, "body")
	}))
	t.Cleanup(origin.Close)
	s := auditServer(t, config.Domain{Host: "c.test", Root: t.TempDir(), Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
		Cache: config.DomainCache{Enabled: true, TTL: 60},
		Proxy: config.ProxyConfig{AllowPrivateUpstreams: true, Upstreams: []config.Upstream{{Address: origin.URL, Weight: 1}}}}, true)
	get := func(path, inm string) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "c.test"
		req.RemoteAddr = "203.0.113.9:4000"
		req.Header.Set("User-Agent", "uwas-test")
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		s.handleRequest(rec, req)
		return fmt.Sprintf("%s%d ", rec.Header().Get("X-Cache"), rec.Code)
	}
	for _, p := range []string{"/200", "/301", "/404"} {
		get(p, "")
	}
	if got := get("/200", `"v1"`) + get("/200", `"old"`) + get("/404", ""); got != "HIT304 HIT200 HIT404 " {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	auditVerdict(t, "F72986", "HIT404 HIT404 HIT301 HIT301 ",
		get("/404", `"v1"`)+get("/404", "*")+get("/301", `"v1"`)+get("/301", "*"))
}
