package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
)

// truncatingOrigin answers /ok in full, breaks off mid-body on /cut and stalls
// mid-body on /stall. The bodies are chunked, so only the abort tells the
// client that the rest is missing.
func truncatingOrigin(t *testing.T) string {
	stop := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "FIRST-HALF")
		w.(http.Flusher).Flush()
		switch {
		case strings.HasSuffix(r.URL.Path, "/cut"):
			panic(http.ErrAbortHandler)
		case strings.HasSuffix(r.URL.Path, "/stall"):
			select {
			case <-stop:
			case <-r.Context().Done():
			}
			return
		}
		io.WriteString(w, "-SECOND-HALF")
	}))
	t.Cleanup(func() { close(stop); origin.Close() })
	return origin.URL
}

// F72931: a location proxy_pass whose upstream broke off mid-body ended the
// response normally, so the client took half a body for the whole.
func TestLocationProxyAbortsTruncatedResponse(t *testing.T) {
	origin := truncatingOrigin(t)
	s := auditServer(t, config.Domain{Host: "t.test", Root: t.TempDir(), Type: "static", SSL: config.SSLConfig{Mode: "off"},
		Proxy: config.ProxyConfig{AllowPrivateUpstreams: true},
		Locations: []config.LocationConfig{{Match: "/api/", ProxyPass: origin,
			RequestTimeout: config.Duration{Duration: 2 * time.Second}}}}, false)
	front := httptest.NewServer(s.handler)
	defer front.Close()
	get := func(path string) string {
		req, _ := http.NewRequest("GET", front.URL+path, nil)
		req.Host = "t.test"
		req.Header.Set("User-Agent", "uwas-test")
		resp, err := front.Client().Do(req)
		if err != nil {
			return "no response: " + err.Error()
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		return fmt.Sprintf("%d %s err=%v", resp.StatusCode, body, err != nil)
	}
	if got := get("/api/ok"); got != "200 FIRST-HALF-SECOND-HALF err=false" {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	auditVerdict(t, "F72931", "200 FIRST-HALF err=true | 200 FIRST-HALF err=true", get("/api/cut")+" | "+get("/api/stall"))
	if n := s.metrics.ActiveConns.Load(); n != 0 {
		t.Errorf("active connections after aborted responses = %d, want 0", n)
	}
}

// F72932: the background refresh and the ESI fragment fetch read the headers as
// they were when the response started, so they missed the no-store the proxy
// sets when the upstream breaks off, and cached the partial body.
func TestTruncatedUpstreamIsNotCachedByRefreshOrESI(t *testing.T) {
	origin := truncatingOrigin(t)
	s := auditServer(t, config.Domain{Host: "t.test", Root: t.TempDir(), Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
		Cache:     config.DomainCache{Enabled: true, TTL: 60, ESI: true},
		Proxy:     config.ProxyConfig{AllowPrivateUpstreams: true, Upstreams: []config.Upstream{{Address: origin, Weight: 1}}},
		Locations: []config.LocationConfig{{Match: "/loc/", ProxyPass: origin}}}, true)
	domain := s.vhosts.Lookup("t.test")
	request := func(path string) *http.Request {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = "t.test"
		r.RemoteAddr = "203.0.113.9:4000"
		return r
	}
	refresh := func(path string) string {
		r := request(path)
		key := s.cache.Key(r)
		s.runRevalidate(domain, s.staleJobFor(key, r, domain, time.Minute, time.Minute))
		if e, _ := s.cache.GetByKey(key); e != nil {
			return "stored:" + string(e.Body)
		}
		return "none"
	}
	fragment := func(path string) string {
		_, _, h, err := s.FetchFragment("t.test", path, request("/"))
		return fmt.Sprintf("%v/%v", err == nil, cache.IsCacheable(request(path), 200, h))
	}
	if a, b, c := refresh("/ok"), fragment("/ok"), fragment("/loc/ok"); a != "stored:FIRST-HALF-SECOND-HALF" || b != "true/true" || c != "true/true" {
		t.Fatalf("control: refresh=%s fragment=%s location fragment=%s", a, b, c)
	}
	t.Log("CONTROL OK")
	auditVerdict(t, "F72932", "refresh=none fragment=true/false location=true/false",
		fmt.Sprintf("refresh=%s fragment=%s location=%s", refresh("/cut"), fragment("/cut"), fragment("/loc/cut")))
}
