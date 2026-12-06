package proxy

import (
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// #136: an upgrade proxied while proxy.websocket is off is hinted in the log,
// once per domain per interval rather than per request.
func TestHintWebSocketOffIsThrottledPerDomain(t *testing.T) {
	h := New(logger.New("error", "text"))
	h.hintWebSocketOff("a.test")
	v, ok := h.wsOffHinted.Load("a.test")
	if !ok {
		t.Fatal("no hint recorded for a.test")
	}
	first := v.(time.Time)
	h.hintWebSocketOff("a.test")
	if v, _ := h.wsOffHinted.Load("a.test"); !v.(time.Time).Equal(first) {
		t.Fatal("hint repeated within the interval")
	}
	h.wsOffHinted.Store("a.test", time.Now().Add(-wsOffHintEvery-time.Second))
	h.hintWebSocketOff("a.test")
	if v, _ := h.wsOffHinted.Load("a.test"); v.(time.Time).Before(first) {
		t.Fatal("hint not repeated after the interval")
	}
	if _, ok := h.wsOffHinted.Load("b.test"); ok {
		t.Fatal("unrelated domain recorded")
	}
}
