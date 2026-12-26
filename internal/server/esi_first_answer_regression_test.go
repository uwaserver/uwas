package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// esiOrigin serves a page with one include, whose fragment counts its renders.
func esiOrigin(t *testing.T) string {
	n := 0
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/frag":
			n++
			w.Header().Set("Cache-Control", "no-store")
			fmt.Fprintf(w, "FRAG%d", n)
		case "/plain":
			io.WriteString(w, "PLAIN")
		case "/big":
			io.WriteString(w, `<!--esi <esi:include src="/frag"/> -->`)
			io.WriteString(w, strings.Repeat("x", maxCacheableBody))
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, `<!--esi <esi:include src="/frag"/> -->`)
		case "/missing":
			w.WriteHeader(404)
			io.WriteString(w, `gone <!--esi <esi:include src="/frag"/> -->`)
		default:
			w.Header().Set("ETag", `"tpl"`)
			io.WriteString(w, `A<!--esi <esi:include src="/frag"/> -->B`)
		}
	}))
	t.Cleanup(origin.Close)
	return origin.URL
}

func esiServer(t *testing.T) func(method, path string, hdr ...string) *httptest.ResponseRecorder {
	s := auditServer(t, config.Domain{Host: "esi.test", Root: t.TempDir(), Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
		Cache: config.DomainCache{Enabled: true, TTL: 60, ESI: true},
		Proxy: config.ProxyConfig{AllowPrivateUpstreams: true, Upstreams: []config.Upstream{{Address: esiOrigin(t), Weight: 1}}}}, true)
	return func(method, path string, hdr ...string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		req.Host = "esi.test"
		req.RemoteAddr = "203.0.113.9:4000"
		req.Header.Set("User-Agent", "uwas-test")
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		s.handler.ServeHTTP(rec, req)
		return rec
	}
}

// F72979: include tags were assembled only on a cache hit. The visitor who
// filled the cache, and everyone whose session cookie bypasses it, received the
// page without its fragments; and the template's own ETag answered 304 to a
// client whose page had been assembled from older fragments.
func TestESIAssembledOnEveryAnswer(t *testing.T) {
	get := esiServer(t)
	if got := get("GET", "/plain").Body.String(); got != "PLAIN" {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK")
	miss := get("GET", "/")
	hit := get("GET", "/")
	session := get("GET", "/", "Cookie", "PHPSESSID=x")
	cond := get("GET", "/", "If-None-Match", `"tpl"`)
	auditVerdict(t, "F72979", ` AFRAG1B "" | HIT AFRAG2B "" |  AFRAG3B "" | 200 AFRAG4B`,
		fmt.Sprintf("%s %s %q | %s %s %q | %s %s %q | %d %s",
			miss.Header().Get("X-Cache"), miss.Body, miss.Header().Get("ETag"),
			hit.Header().Get("X-Cache"), hit.Body, hit.Header().Get("ETag"),
			session.Header().Get("X-Cache"), session.Body, session.Header().Get("ETag"), cond.Code, cond.Body))
}

func TestESIHoldEdges(t *testing.T) {
	get := esiServer(t)
	// Not HTML: passed on as it is. Error pages keep their status.
	if got := get("GET", "/text").Body.String(); !strings.HasPrefix(got, "<!--esi") {
		t.Errorf("text/plain body = %q", got)
	}
	if rec := get("GET", "/missing"); rec.Code != 404 || !strings.HasPrefix(rec.Body.String(), "gone FRAG") {
		t.Errorf("404 page = %d %q", rec.Code, rec.Body)
	}
	if rec := get("HEAD", "/"); rec.Code != 200 {
		t.Errorf("HEAD = %d", rec.Code)
	}
	// Too large to hold: every byte is still delivered.
	if n := get("GET", "/big").Body.Len(); n != maxCacheableBody+len(`<!--esi <esi:include src="/frag"/> -->`) {
		t.Errorf("large page = %d bytes", n)
	}
}
