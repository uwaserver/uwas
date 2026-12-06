package admin

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// #159: with the global cache off, the stats answer lists the domains whose
// own cache setting is on (and therefore inert).
func TestCacheStatsDisabledListsDomainsWithCache(t *testing.T) {
	s := testServer()
	s.cache = nil
	s.config.Domains = []config.Domain{
		{Host: "b.example", Type: "php", Cache: config.DomainCache{Enabled: true}},
		{Host: "c.example", Type: "static"},
	}
	rec := httptest.NewRecorder()
	s.handleCacheStats(rec, withAdminContext(httptest.NewRequest("GET", "/api/v1/cache/stats", nil)))
	var body CacheDisabledResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	if body.Enabled || len(body.DomainsWithCache) != 1 || body.DomainsWithCache[0] != "b.example" {
		t.Fatalf("response = %+v, want disabled with [b.example]", body)
	}
}
