package admin

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/dnsmanager"
)

type f73372Provider struct {
	dnsmanager.Provider
	err error
}

func (p f73372Provider) FindZoneByDomain(string) (*dnsmanager.Zone, error) {
	return &dnsmanager.Zone{ID: "z", Name: "example.com"}, nil
}
func (p f73372Provider) ListRecords(string) ([]dnsmanager.Record, error) { return nil, p.err }

// F73372: the DNS page said only "failed to list DNS records", while every other
// DNS action gives the provider's reason.
func TestDNSRecordListFailureGivesReason(t *testing.T) {
	s := testServer()
	s.config.Domains = []config.Domain{{Host: "example.com", Type: "static"}}
	orig := testDNSProviderHook
	defer func() { testDNSProviderHook = orig }()
	get := func(err error) *httptest.ResponseRecorder {
		testDNSProviderHook = func() dnsmanager.Provider { return f73372Provider{err: err} }
		req := withAdminContext(httptest.NewRequest("GET", "/api/v1/dns/example.com/records", nil))
		req.SetPathValue("domain", "example.com")
		w := httptest.NewRecorder()
		s.handleDNSRecords(w, req)
		return w
	}
	if w := get(nil); w.Code != http.StatusOK {
		t.Fatalf("control: %d %s", w.Code, w.Body)
	}
	t.Log("CONTROL OK")
	if w := get(errors.New("token lacks Zone.DNS read")); !strings.Contains(w.Body.String(), "token lacks Zone.DNS read") {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED the provider's reason ACTUAL %d %s", w.Code, w.Body)
	}
}
