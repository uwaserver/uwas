package proxy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/router"
)

type retryTargetRecorder struct {
	seen []string
	fail int
}

func (p *retryTargetRecorder) RoundTrip(r *http.Request) (*http.Response, error) {
	p.seen = append(p.seen, r.URL.Port())
	if len(p.seen) <= p.fail {
		return nil, errors.New("connection refused")
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: http.NoBody, Request: r}, nil
}

func TestRetryUsesLeastBusyUntriedBackend(t *testing.T) {
	check := func(fail int) string {
		h, d := New(newTestLogger()), newTestDomain()
		probe := &retryTargetRecorder{fail: fail}
		h.getTransport(d)
		h.transports.Range(func(k, v any) bool { h.transports.Store(k, probe); return true })
		pool := NewUpstreamPool([]UpstreamConfig{{Address: "127.0.0.1:8001"}, {Address: "127.0.0.1:8002"}, {Address: "127.0.0.1:8003"}})
		for i, b := range pool.All() {
			b.ActiveConns.Store([]int64{12, 0, 1}[i])
		}
		rec := httptest.NewRecorder()
		ctx := router.AcquireContext(rec, httptest.NewRequest("GET", "/", nil))
		defer router.ReleaseContext(ctx)
		h.Serve(ctx, d, pool, &LeastConn{})
		if rec.Code != 200 {
			t.Fatal(rec.Code)
		}
		return strings.Join(probe.seen, ",")
	}
	for failures, want := range []string{"8002", "8002,8003", "8002,8003,8001"} {
		if got := check(failures); got != want {
			t.Errorf("%d failures: attempts %s, want %s", failures, got, want)
		}
	}
}
