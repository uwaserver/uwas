package authmw

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F73437: the dashboard sends X-Requested-With on every request, so the
// preflight answer has to allow it or `npm run dev` cannot reach the API.
func TestF73437PreflightAllowsDashboardHeaders(t *testing.T) {
	h := New(Deps{
		GetAPIKey:       func() string { return "secret-admin-key-123456" },
		GetUsersEnabled: func() bool { return false },
		GetTOTPSecret:   func() string { return "" },
		CheckRateLimit:  func(string) bool { return false },
		RecordFailure:   func(string) {},
	}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	allowed := func(origin string) string {
		req := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:9443/api/v1/domains", nil)
		req.Host, req.RemoteAddr = "127.0.0.1:9443", "127.0.0.1:12345"
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return strings.ToLower(rec.Header().Get("Access-Control-Allow-Headers"))
	}
	got := allowed("http://localhost:5173")
	for _, name := range []string{"authorization", "content-type", "x-session-token", "x-totp-code", "x-pin-code", "x-requested-with"} {
		if !strings.Contains(got, name) {
			t.Errorf("Access-Control-Allow-Headers = %q, missing %s", got, name)
		}
	}
	if got := allowed("https://evil.example"); got != "" { // control
		t.Errorf("foreign origin was allowed headers %q", got)
	}
}
