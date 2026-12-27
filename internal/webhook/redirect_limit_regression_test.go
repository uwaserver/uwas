package webhook

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// F73093: the delivery client's own CheckRedirect replaced net/http's limit of
// 10 hops without keeping it, so one event sent to a 307 loop was POSTed again
// and again until the timeout, on every retry.
func TestRedirectLoopStopsAfterTenHops(t *testing.T) {
	run := func(redirects int64) (int64, bool) {
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if n := hits.Add(1); n <= redirects {
				http.Redirect(w, r, "/"+strconv.FormatInt(n, 10), http.StatusTemporaryRedirect)
			}
		}))
		defer srv.Close()
		lg := &f22200Logger{}
		m := &Manager{logger: lg, urlSafe: func(string) error { return nil }, done: make(chan struct{})}
		m.deliver(&queuedEvent{
			webhook: WebhookConfig{URL: srv.URL, Enabled: true, RetryMax: -1, Timeout: 5 * time.Second},
			event:   Event{ID: "e1", Type: EventTest, Timestamp: time.Now()},
		})
		return hits.Load(), lg.has("webhook delivered")
	}
	if n, ok := run(3); n != 4 || !ok {
		t.Fatalf("control: a 3-hop 307 chain must deliver, hits=%d ok=%v", n, ok)
	}
	t.Log("CONTROL OK")
	// 60 redirects, not an endless loop, so the unfixed run is quick too.
	if n, ok := run(60); n > 10 || ok {
		t.Fatalf("PROBLEM CONFIRMED: EXPECTED: at most 10 requests, not delivered; ACTUAL: %d requests, delivered=%v", n, ok)
	}
}
