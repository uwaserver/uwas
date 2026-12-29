package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/router"
)

func TestProxyPreservesEmptyQuery(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Target", r.RequestURI)
	}))
	defer up.Close()
	pool := NewUpstreamPool([]UpstreamConfig{{Address: up.URL, Weight: 1}})
	h := New(newTestLogger())
	for _, target := range []string{"/search", "/search?", "/a%2Fb?", "/search?q=1"} {
		rec := httptest.NewRecorder()
		ctx := router.AcquireContext(rec, httptest.NewRequest("GET", target, nil))
		h.Serve(ctx, newTestDomain(), pool, NewBalancer("round_robin"))
		router.ReleaseContext(ctx)
		if got := rec.Header().Get("X-Target"); got != target {
			t.Errorf("upstream got %q, want %q", got, target)
		}
	}
}
