package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73197: the page and fragment caches cut the port off the Host, so a site on
// "shop.test:8443" and the one on "shop.test", two sites to the router, served
// each other's pages.
func TestPageCacheKeepsSitesOnAPortApart(t *testing.T) {
	site := func(host, name string) config.Domain {
		root := t.TempDir()
		os.WriteFile(filepath.Join(root, "p.html"), []byte(name), 0o644)
		os.WriteFile(filepath.Join(root, "f.html"), []byte("frag-"+name), 0o644)
		os.WriteFile(filepath.Join(root, "e.html"), []byte(name+`:<!--esi <esi:include src="/f.html"/> -->`), 0o644)
		return config.Domain{Host: host, Root: root, Type: "static", SSL: config.SSLConfig{Mode: "off"},
			Cache: config.DomainCache{Enabled: true, TTL: 60, ESI: true}}
	}
	a, b := site("shop.test", "A"), site("shop.test:8443", "B")
	base := auditServer(t, a, true)
	s := New(&config.Config{Global: base.config.Global, Domains: []config.Domain{a, b}}, base.logger)
	t.Cleanup(func() { s.cancel(); s.domainLogs.Close() })
	get := func(host, path string) string {
		rec := auditDo(s, "GET", host, path)
		return strings.TrimSpace(rec.Body.String()) + "/" + rec.Header().Get("X-Cache")
	}
	// Control: a port no site is configured on is a spelling of the plain host
	// and shares its entry.
	get("shop.test", "/p.html")
	if got := get("shop.test:9000", "/p.html"); got != "A/HIT" {
		t.Fatalf("control: %s", got)
	}
	if got := get("shop.test", "/e.html"); !strings.HasPrefix(got, "A:frag-A/") {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	page := get("shop.test:8443", "/p.html")
	esi := strings.SplitN(get("shop.test:8443", "/e.html"), "/", 2)[0]
	again := get("shop.test:8443", "/p.html")
	auditVerdict(t, "F73197", "B B:frag-B B/HIT", strings.SplitN(page, "/", 2)[0]+" "+esi+" "+again)
}

func TestCacheInvalidationKeepsPortSitesDistinct(t *testing.T) {
	site := func(host, name string) config.Domain {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "p.txt"), []byte(name), 0644); err != nil {
			t.Fatal(err)
		}
		return config.Domain{Host: host, Root: root, Type: "static", SSL: config.SSLConfig{Mode: "off"}, Cache: config.DomainCache{Enabled: true, TTL: 3600}}
	}
	a, b, c := site("shop.test", "before"), site("shop.test:8443", "port"), site("shop.test", "after")
	base := auditServer(t, a, true)
	s := New(&config.Config{Global: base.config.Global, Domains: []config.Domain{a, b}}, base.logger)
	t.Cleanup(func() { s.cancel(); s.domainLogs.Close() })
	get := func() string {
		r := auditDo(s, "GET", a.Host, "/p.txt")
		return r.Body.String() + "/" + r.Header().Get("X-Cache")
	}
	apply := func(ds []config.Domain) { s.vhosts.Update(ds); s.pruneDomainStats(ds) }
	get()
	apply([]config.Domain{a, b})
	if got := get(); got != "before/HIT" {
		t.Fatal(got)
	}
	apply([]config.Domain{c, b})
	if got := get(); !strings.HasPrefix(got, "after/") {
		t.Errorf("after root change got %q, want content from the new root", got)
	}
}
