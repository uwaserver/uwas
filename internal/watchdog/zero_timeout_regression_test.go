package watchdog

import (
	"context"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// F72760: Run must default non-positive Config.Timeout instead of passing 0 to
// context.WithTimeout (which expires immediately).
func TestRunDefaultsZeroTimeout(t *testing.T) {
	w := New(Config{
		Enabled:  true,
		Interval: 10 * time.Millisecond,
		Timeout:  0,
		Failures: 1,
	}, "127.0.0.1:0", false, logger.New("error", "text"))

	var probeErr error
	w.SetProbe(func(ctx context.Context) error {
		probeErr = ctx.Err()
		return probeErr
	})

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
	defer cancel()
	w.Run(ctx)

	if !w.Healthy() || probeErr != nil {
		t.Fatalf("healthy=%v probeErr=%v, want healthy=true err=nil", w.Healthy(), probeErr)
	}
}
