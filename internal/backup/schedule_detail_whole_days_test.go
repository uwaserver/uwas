package backup

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// parseReportedInterval mirrors how the schedule PUT and the dashboard read the
// interval back: a Go duration, or "<n>d" days.
func parseReportedInterval(s string) (time.Duration, error) {
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}
	n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
	return time.Duration(n) * 24 * time.Hour, err
}

// The dashboard prefills the schedule form from ScheduleDetail and saves it
// back, so the reported interval must denote the running one: "1d" for 36h
// turned the schedule into 24h on the next save (F69600).
func TestScheduleDetailIntervalRoundTripsExactly(t *testing.T) {
	for _, d := range []time.Duration{
		time.Hour, 23 * time.Hour, 24 * time.Hour, 25 * time.Hour, 36 * time.Hour,
		36*time.Hour + 30*time.Minute, 48 * time.Hour, 60 * time.Hour, 169 * time.Hour, 720 * time.Hour,
	} {
		m, _ := testManager(t)
		m.mu.Lock()
		m.schedule = d
		m.mu.Unlock()
		rep := m.ScheduleDetail().Interval
		got, err := parseReportedInterval(rep)
		if err != nil || got != d {
			t.Errorf("schedule %v reported as %q, which reads back as %v (err %v)", d, rep, got, err)
		}
	}
}
