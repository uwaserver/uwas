package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// canaryVisitor is a browser: it keeps the cookies it is given.
type canaryVisitor struct{ cookie *http.Cookie }

func (v *canaryVisitor) visit(cr *CanaryRouter, cfg config.CanaryConfig) bool {
	req := httptest.NewRequest("GET", "/", nil)
	if v.cookie != nil {
		req.AddCookie(v.cookie)
	}
	rec := httptest.NewRecorder()
	canary, sticky := cr.Route(req, cfg)
	if canary {
		sticky = "true" // what Serve sends
	}
	if sticky != "" {
		SetCanaryCookie(rec, req, cfg, sticky)
	}
	for _, c := range rec.Result().Cookies() {
		v.cookie = c
	}
	return canary
}

func canaryShare(vs []*canaryVisitor, cr *CanaryRouter, cfg config.CanaryConfig, visits int) float64 {
	n := 0
	for _, v := range vs {
		hit := false
		for range visits {
			hit = v.visit(cr, cfg)
		}
		if hit {
			n++
		}
	}
	return 100 * float64(n) / float64(len(vs))
}

// F73450: only canary visitors got a cookie, so everyone else was drawn again
// on each request and nearly all ended up on the canary.
func TestCanaryShareStaysAtWeight(t *testing.T) {
	cfg := config.CanaryConfig{Enabled: true, Weight: 10}
	cr := NewCanaryRouter(cfg, "round_robin", newTestLogger())
	vs := make([]*canaryVisitor, 5000)
	for i := range vs {
		vs[i] = &canaryVisitor{}
	}
	if got := canaryShare(vs, cr, cfg, 1); got < 7 || got > 13 {
		t.Fatalf("control: share after one visit = %.1f%%", got)
	}
	if got := canaryShare(vs, cr, cfg, 50); got < 7 || got > 13 {
		t.Errorf("share after 50 more visits = %.1f%%, want about 10%%", got)
	}
	// Raising the weight moves the right number of known visitors.
	cfg.Weight = 50
	if got := canaryShare(vs, cr, cfg, 5); got < 45 || got > 55 {
		t.Errorf("share after raising the weight to 50 = %.1f%%", got)
	}
	cfg.Weight = 100
	if got := canaryShare(vs, cr, cfg, 1); got != 100 {
		t.Errorf("share at weight 100 = %.1f%%", got)
	}
}
