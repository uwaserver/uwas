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

// F72979 (completion): an assembled page kept its template's Cache-Control, so
// a CDN stored one visitor's fragments for everyone.
func TestAssembledPageIsNoMorePublicThanItsFragments(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		page := func(cc, frag string) {
			w.Header().Set("Cache-Control", cc)
			w.Header().Set("CDN-Cache-Control", "max-age=900")
			fmt.Fprintf(w, `<!--esi <esi:include src="%s"/> -->`, frag)
		}
		const public = "public, max-age=600"
		switch r.URL.Path {
		case "/frag/who":
			fmt.Fprintf(w, "who=%s%s", r.Header.Get("Cookie"), r.Header.Get("Authorization"))
		case "/frag/nostore":
			w.Header().Set("Cache-Control", "no-store")
		case "/frag/private":
			w.Header().Set("Cache-Control", "private")
		case "/frag/cookie":
			w.Header().Set("Set-Cookie", "a=b")
		case "/frag/nested":
			io.WriteString(w, `<!--esi <esi:include src="/frag/private"/> -->`)
		case "/strict":
			page("no-store", "/frag/who")
		case "/noinclude":
			w.Header().Set("Cache-Control", public)
			io.WriteString(w, "<!--esi nothing -->")
		default:
			page(public, "/frag"+r.URL.Path)
		}
	}))
	t.Cleanup(origin.Close)
	s := auditServer(t, config.Domain{Host: "p.test", Root: t.TempDir(), Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
		Cache: config.DomainCache{Enabled: true, TTL: 60, ESI: true},
		Proxy: config.ProxyConfig{AllowPrivateUpstreams: true, Upstreams: []config.Upstream{{Address: origin.URL, Weight: 1}}}}, true)
	get := func(path string, hdr ...string) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "p.test"
		req.RemoteAddr = "203.0.113.9:4000"
		req.Header.Set("User-Agent", "uwas-test")
		if len(hdr) == 2 {
			req.Header.Set(hdr[0], hdr[1])
		}
		s.handleRequest(rec, req)
		if len(hdr) == 2 && strings.HasPrefix(hdr[1], "PHPSESSID") && rec.Body.String() != "who="+hdr[1] {
			t.Errorf("%s %v: body %q", path, hdr, rec.Body)
		}
		return rec.Header().Get("Cache-Control") + "/" + rec.Header().Get("CDN-Cache-Control")
	}
	const open, closed = "public, max-age=600/max-age=900", "private, no-cache/"
	if got := get("/who") + " " + get("/who") + " " + get("/noinclude", "Cookie", "u=1"); got != open+" "+open+" public, max-age=600/" {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	var want, got []string
	check := func(name, exp, act string) {
		want, got = append(want, name+"="+exp), append(got, name+"="+act)
	}
	check("cookie-hit", closed, get("/who", "Cookie", "u=1"))
	check("session-bypass", closed, get("/who", "Cookie", "PHPSESSID=1"))
	check("authorization", closed, get("/who?x", "Authorization", "Bearer t"))
	check("strict-origin", "no-store/", get("/strict", "Cookie", "u=1"))
	for _, p := range []string{"private", "cookie", "nested"} {
		check(p+"-miss", closed, get("/"+p))
		check(p+"-hit", closed, get("/"+p))
	}
	check("nostore-miss", "private, no-store/", get("/nostore"))
	check("nostore-hit", "private, no-store/", get("/nostore"))
	check("anonymous-again", open, get("/who"))
	auditVerdict(t, "F72979", strings.Join(want, "\n"), strings.Join(got, "\n"))
}
