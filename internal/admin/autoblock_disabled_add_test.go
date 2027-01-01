package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/autoblock"
	"github.com/uwaserver/uwas/internal/logger"
)

func TestAutoBlockAddNeedsAutoblockEnabled(t *testing.T) {
	for enabled, want := range map[bool]int{true: http.StatusOK, false: http.StatusNotImplemented} {
		s := testServer()
		b := autoblock.New(autoblock.Config{Enabled: enabled}, logger.New("error", "text"))
		s.SetAutoBlocker(b)
		rec := httptest.NewRecorder()
		req := withAdminContext(httptest.NewRequest(http.MethodPost, "/api/v1/autoblock", strings.NewReader(`{"ip":"198.51.100.7"}`)))
		s.handleAutoBlockAdd(rec, req)
		if rec.Code != want || (len(b.List()) == 1) != enabled {
			t.Errorf("enabled=%v: %d %s, %d listed", enabled, rec.Code, rec.Body, len(b.List()))
		}
	}
}
