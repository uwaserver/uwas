package bandwidth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// F72758: Middleware must roll over expired daily/monthly windows before
// checking usage.Blocked, matching IsBlocked and GetStatus.
func TestMiddlewareRollsOverEndedWindow(t *testing.T) {
	m := NewManager([]config.Domain{{
		Host: "ex.com",
		Bandwidth: config.BandwidthConfig{
			Enabled:      true,
			DailyLimit:   1000,
			MonthlyLimit: 1 << 40,
			Action:       "block",
		},
	}})
	m.Record("ex.com", 1000)

	m.mu.RLock()
	usage := m.usage["ex.com"]
	m.mu.RUnlock()
	usage.mu.Lock()
	if !usage.Blocked {
		usage.mu.Unlock()
		t.Fatal("expected domain to be blocked after hitting DailyLimit")
	}
	usage.DailyReset = time.Now().Add(-25 * time.Hour)
	usage.mu.Unlock()

	h := m.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "http://ex.com/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Middleware after daily window expiry returned %d (%s), want 200", rec.Code, rec.Body.String())
	}
}
