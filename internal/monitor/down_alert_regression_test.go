package monitor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73023: a site found down was only logged. The README promises "per-domain
// health checks with alerting" and the alerter has a "domain_down" type, but
// nothing raised it.
func TestDownSiteRaisesOneAlertPerOutage(t *testing.T) {
	var code atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(int(code.Load())) }))
	defer srv.Close()
	d := config.Domain{Host: srv.Listener.Addr().String()}
	m := New([]config.Domain{d}, testLogger())
	alerts := 0
	n, ok := any(m).(interface {
		SetOnDown(func(host, reason string))
	})
	if ok {
		n.SetOnDown(func(host, reason string) {
			if host != d.Host || reason == "" {
				t.Errorf("alert for %q: %q", host, reason)
			}
			alerts++
		})
	}
	check := func(status, times, want int, dom config.Domain, what string) {
		t.Helper()
		code.Store(int32(status))
		for range times {
			m.checkDomain(context.Background(), dom)
		}
		if alerts != want {
			t.Errorf("%s: EXPECTED: %d alerts ACTUAL: %d", what, want, alerts)
		}
	}
	check(200, 2, 0, d, "healthy")
	check(502, 1, 0, d, "one blip")
	check(200, 1, 0, d, "recovered")
	t.Log("CONTROL OK")
	check(502, 4, 1, d, "outage")
	check(200, 1, 1, d, "back up")
	check(401, 3, 1, d, "degraded only")
	check(502, 1, 2, d, "degraded, then down")
	check(200, 1, 2, d, "back up again")
	maint := d
	maint.Maintenance.Enabled = true
	check(503, 3, 2, maint, "maintenance page")
	check(503, 1, 3, d, "still 503 after maintenance")

	// A check cut short by the shutdown says nothing about the site.
	check(200, 1, 3, d, "up")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.checkDomain(ctx, d)
	m.checkDomain(ctx, d)
	if alerts != 3 {
		t.Errorf("shutdown raised an alert: %d", alerts)
	}
	if !ok || t.Failed() {
		t.Fatal("PROBLEM CONFIRMED")
	}
}
