package apps

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73013: the app definition returned by the API left out startup_timeout, so
// the edit form showed the field empty for an app that has one.
func TestGetReturnsStartupTimeout(t *testing.T) {
	mgr := apps.NewManager(apps.NewStore(t.TempDir()), nil)
	if err := mgr.Register(&apps.App{Name: "slow", Runtime: apps.RuntimeCustom, Command: "sleep 1", Port: 18181, Disabled: true, StartupTimeout: 120}); err != nil {
		t.Fatal(err)
	}
	h := New(&updInvalidDeps{mgr: mgr})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/apps/slow", nil)
	req.SetPathValue("name", "slow")
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	var resp struct{ App apps.App }
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.App.Port != 18181 {
		t.Fatalf("control: port = %d", resp.App.Port)
	}
	if resp.App.StartupTimeout != 120 {
		t.Errorf("startup_timeout = %d, want 120", resp.App.StartupTimeout)
	}
}
