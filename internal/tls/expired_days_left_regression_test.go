package uwastls

import (
	"context"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73261: a certificate that expired hours ago was reported with 0 days left,
// the value of one that is still valid today.
func TestExpiryCallbackTellsExpiredFromLastDay(t *testing.T) {
	for _, c := range []struct {
		name string
		left time.Duration
		want int
	}{
		{"control", 10*24*time.Hour + time.Hour, 10},
		{"last day", 10 * time.Hour, 0},
		{"expired today", -10 * time.Hour, -1},
	} {
		m := NewManager(config.ACMEConfig{Storage: t.TempDir()}, nil, logger.New("error", "text"))
		got := 99
		m.SetOnCertExpiry(func(_ string, days int) { got = days })
		m.renewOne(context.Background(), renewalCandidate{host: "a.test", remaining: c.left, alertOnly: true})
		if got != c.want {
			t.Errorf("%s: EXPECTED: %d ACTUAL: %d PROBLEM CONFIRMED", c.name, c.want, got)
		} else {
			t.Logf("%s OK", c.name)
		}
	}
}
