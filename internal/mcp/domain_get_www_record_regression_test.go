package mcp

import (
	"encoding/json"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/metrics"
)

// F72849: with a "www." redirect record listed before the site, domain_get
// returned the redirect record; the admin API's domain detail returns the site.
func TestDomainGetPrefersSiteOverWWWRecord(t *testing.T) {
	site := config.Domain{Host: "example.com", Type: "static"}
	www := config.Domain{Host: "www.example.com", Type: "redirect", Redirect: config.RedirectConfig{Target: "https://example.com"}}
	for _, domains := range [][]config.Domain{{site, www}, {www, site}} {
		s := New(&config.Config{Domains: domains}, logger.New("error", "text"), metrics.New())
		out, err := s.CallTool("domain_get", json.RawMessage(`{"host":"example.com"}`))
		if err != nil {
			t.Fatal(err)
		}
		if d := out.(config.Domain); d.Host != "example.com" || d.Type != "static" {
			t.Errorf("%s first: got %s (%s), want the site", domains[0].Host, d.Host, d.Type)
		}
	}
}
