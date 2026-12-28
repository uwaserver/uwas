package admin

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/selfupdate"
	"github.com/uwaserver/uwas/internal/services"
)

// F73275 / F73282: a failed service action or self-update answered only
// "service restart failed" / "update failed"; the reason was in the server log
// alone, out of reach of someone working from the panel.
func TestSystemActionFailuresGiveTheReason(t *testing.T) {
	oldR, oldC, oldU := servicesRestartService, selfupdate.CheckUpdateFn, selfupdate.UpdateFn
	t.Cleanup(func() { servicesRestartService, selfupdate.CheckUpdateFn, selfupdate.UpdateFn = oldR, oldC, oldU })
	s := testServer()
	do := func(h http.HandlerFunc) *httptest.ResponseRecorder {
		req := withAdminContext(httptest.NewRequest(http.MethodPost, "/x", nil))
		req.SetPathValue("name", "cron")
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}

	servicesRestartService = func(string) error { return fmt.Errorf("%w: nope", services.ErrUnknownService) }
	if rec := do(s.handleServiceRestart); rec.Code != http.StatusNotFound {
		t.Fatalf("control: %d %s", rec.Code, rec.Body)
	}
	t.Log("CONTROL OK")

	servicesRestartService = func(string) error { return errors.New("exit status 1: Unit cron.service is masked.") }
	if rec := do(s.handleServiceRestart); rec.Code != 500 || !strings.Contains(rec.Body.String(), "is masked") {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED the reason, ACTUAL %d %s", rec.Code, rec.Body)
	}
	selfupdate.CheckUpdateFn = func(string) (*selfupdate.ReleaseInfo, error) {
		return &selfupdate.ReleaseInfo{UpdateAvail: true, LatestVersion: "9.9.9"}, nil
	}
	selfupdate.UpdateFn = func(string) error { return errors.New("create temp: read-only file system") }
	if rec := do(s.handleUpdate); rec.Code != 500 || !strings.Contains(rec.Body.String(), "read-only file system") {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED the reason, ACTUAL %d %s", rec.Code, rec.Body)
	}
	selfupdate.CheckUpdateFn = func(string) (*selfupdate.ReleaseInfo, error) { return nil, errors.New("GitHub API returned 403") }
	if rec := do(s.handleUpdateCheck); rec.Code != 500 || !strings.Contains(rec.Body.String(), "returned 403") {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED the reason, ACTUAL %d %s", rec.Code, rec.Body)
	}
}
