package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73081: an update with an empty "ip" answered 200 and kept the address, so
// a domain could not go back to the shared addresses ("Default" on the IP
// Management page).
func TestUpdateDomainClearsDedicatedIP(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"control_new_address", `{"ip":"10.0.0.6"}`, "10.0.0.6"},
		{"control_field_left_out", `{"type":"static"}`, "10.0.0.5"},
		{"control_null", `{"ip":null,"type":"static"}`, "10.0.0.5"},
		{"empty_clears", `{"ip":""}`, ""},
		{"empty_clears_any_key_case", `{"IP":""}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer()
			s.config.Global.WebRoot = t.TempDir()
			s.config.Domains = []config.Domain{{Host: "example.test", Type: "static", IP: "10.0.0.5", SSL: config.SSLConfig{Mode: "off"}}}
			req := httptest.NewRequest("PUT", "/api/v1/domains/example.test", strings.NewReader(tc.body))
			req.SetPathValue("host", "example.test")
			rec := httptest.NewRecorder()
			s.handleUpdateDomain(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", rec.Code, rec.Body.String())
			}
			if got := s.config.Domains[0].IP; got != tc.want {
				t.Fatalf("EXPECTED: ip %q ACTUAL: ip %q", tc.want, got)
			}
		})
	}
}
