package authmw

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// F72710: CSRF check must not let Referer override an explicitly disallowed Origin.
func TestCSRFDisallowedOriginNotOverriddenByReferer(t *testing.T) {
	const apiKey = "secret-admin-key-123456"
	handler := New(Deps{
		GetAPIKey:       func() string { return apiKey },
		GetUsersEnabled: func() bool { return false },
		GetTOTPSecret:   func() string { return "" },
		CheckRateLimit:  func(string) bool { return false },
		RecordFailure:   func(string) {},
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name    string
		origin  string
		referer string
		want    int
	}{
		{"evil origin with matching referer", "https://evil.example", "http://admin.example.com/dashboard", http.StatusForbidden},
		{"null origin with matching referer", "null", "http://admin.example.com/dashboard", http.StatusForbidden},
		{"absent origin with matching referer", "", "http://admin.example.com/dashboard", http.StatusOK},
		{"matching origin", "http://admin.example.com", "", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://admin.example.com/api/v1/domains", nil)
			req.Host = "admin.example.com"
			req.RemoteAddr = "127.0.0.1:12345"
			req.Header.Set("Authorization", "Bearer "+apiKey)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.referer != "" {
				req.Header.Set("Referer", tc.referer)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("status = %d, want %d (body=%s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

// A loopback Origin is only a trusted local-development origin when the
// request itself targets a loopback host. Trusting it unconditionally let any
// page the admin visited from localhost POST cross-site to a remote dashboard.
func TestCSRFCrossOriginLoopbackOriginRejectedForRemoteHost(t *testing.T) {
	const apiKey = "secret-admin-key-123456"
	handler := New(Deps{
		GetAPIKey:       func() string { return apiKey },
		GetUsersEnabled: func() bool { return false },
		GetTOTPSecret:   func() string { return "" },
		CheckRateLimit:  func(string) bool { return false },
		RecordFailure:   func(string) {},
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name   string
		host   string
		origin string
		want   int
	}{
		{"loopback origin to remote dashboard", "admin.example.com", "http://localhost:3000", http.StatusForbidden},
		{"loopback IP origin to remote dashboard", "admin.example.com", "http://127.0.0.1:5173", http.StatusForbidden},
		{"ipv6 loopback origin to remote dashboard", "admin.example.com", "http://[::1]:8080", http.StatusForbidden},
		{"loopback origin to loopback dashboard (local dev)", "localhost:8080", "http://localhost:3000", http.StatusOK},
		{"dashboard origin", "admin.example.com", "http://admin.example.com", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/api/v1/domains", nil)
			req.Host = tc.host
			req.RemoteAddr = "203.0.113.9:12345"
			req.Header.Set("Authorization", "Bearer "+apiKey)
			req.Header.Set("Origin", tc.origin)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("status = %d, want %d (body=%s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
