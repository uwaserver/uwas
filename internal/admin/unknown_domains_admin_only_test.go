package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/router"
)

// F73441: every other unknown-domains action is for admins only, but the list
// itself, with the host names other people point at this server, was open to
// resellers and users.
func TestF73441UnknownDomainsListIsAdminOnly(t *testing.T) {
	s := testServer()
	tracker := router.NewUnknownHostTracker()
	tracker.Record("someone-else.example")
	s.SetUnknownHostTracker(tracker)

	list := func(wrap func(*http.Request) *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, wrap(httptest.NewRequest("GET", "/api/v1/unknown-domains", nil)))
		return rec
	}
	if rec := list(withAdminContext); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "someone-else.example") {
		t.Fatalf("control: admin got %d %s", rec.Code, rec.Body)
	}
	t.Log("CONTROL OK")
	for role, wrap := range map[string]func(*http.Request) *http.Request{"reseller": withResellerContext, "user": withUserContext} {
		if rec := list(wrap); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "someone-else") {
			t.Errorf("PROBLEM CONFIRMED %s EXPECTED: 403 ACTUAL: %d %s", role, rec.Code, rec.Body)
		}
	}
}
