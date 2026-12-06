package backup

import (
	"testing"
	"time"
)

// #163: an enabled schedule reports its next run before this process has run
// a backup, for an interval and for a cron expression.
func TestScheduleDetailNextBeforeFirstRun(t *testing.T) {
	m, _ := scheduledManager(t)

	before := time.Now()
	m.ScheduleBackup(6 * time.Hour)
	d := m.ScheduleDetail()
	next, err := time.Parse(time.RFC3339, d.NextBackup)
	if err != nil {
		t.Fatalf("interval schedule: next_backup = %q: %v", d.NextBackup, err)
	}
	if next.Before(before.Add(6*time.Hour).Add(-time.Second)) || next.After(time.Now().Add(6*time.Hour).Add(time.Second)) {
		t.Fatalf("interval next_backup = %v, want ~6h from start", next)
	}
	if d.LastBackup != "" || d.Keep <= 0 {
		t.Fatalf("last=%q keep=%d, want empty last and a positive keep", d.LastBackup, d.Keep)
	}

	m.ScheduleBackupCron("0 3 * * *")
	d = m.ScheduleDetail()
	if d.Cron != "0 3 * * *" || d.Interval != "" || d.NextBackup == "" {
		t.Fatalf("cron schedule detail = %+v", d)
	}
	m.ScheduleBackup(0)
}
