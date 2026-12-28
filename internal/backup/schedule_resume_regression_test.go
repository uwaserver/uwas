package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

func waitNext(t *testing.T, m *BackupManager, want time.Time) (time.Time, bool) {
	t.Helper()
	var next time.Time
	for i := 0; i < 100; i++ {
		var err error
		if next, err = time.Parse(time.RFC3339, m.ScheduleDetail().NextBackup); err != nil {
			t.Fatal(err)
		}
		if d := next.Sub(want); d > -5*time.Second && d < 5*time.Second {
			return next, true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return next, false
}

// F73315: the interval started anew with every start of UWAS, so "every 30 days"
// never ran on a server restarted (or updated) once a month. It is counted from
// the newest full backup at the destination.
func TestIntervalScheduleCountsFromTheLastBackup(t *testing.T) {
	const month = 30 * 24 * time.Hour
	start := func(name string, age time.Duration) *BackupManager {
		dir := t.TempDir()
		m := New(config.BackupConfig{Local: config.BackupLocalConfig{Path: dir}}, logger.New("error", "text"))
		if name != "" {
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			at := time.Now().Add(-age)
			if err := os.Chtimes(p, at, at); err != nil {
				t.Fatal(err)
			}
		}
		m.ScheduleBackup(month)
		t.Cleanup(m.Stop)
		return m
	}
	now := time.Now()
	if next, ok := waitNext(t, start("", 0), now.Add(month)); !ok {
		t.Fatalf("control: no backup yet: next = %v", next)
	}
	// A site backup is not a run of the schedule.
	if next, ok := waitNext(t, start("uwas-domain-a.test-1.tar.gz", month/2), now.Add(month)); !ok {
		t.Fatalf("control: site backup: next = %v", next)
	}
	t.Log("CONTROL OK")
	if next, ok := waitNext(t, start("uwas-backup-1.tar.gz", month-24*time.Hour), now.Add(24*time.Hour)); !ok {
		t.Errorf("EXPECTED: next backup in 1 day\nACTUAL: in %v\nPROBLEM CONFIRMED", time.Until(next).Round(time.Hour))
	}
	// Overdue: soon, but not in the middle of the start.
	m := start("uwas-backup-1.tar.gz", 2*month)
	next, _ := waitNext(t, m, now.Add(5*time.Minute))
	if d := time.Until(next); d < time.Minute || d > 10*time.Minute {
		t.Errorf("EXPECTED: an overdue backup within minutes\nACTUAL: in %v\nPROBLEM CONFIRMED", d.Round(time.Hour))
	}
}

// A destination that cannot be listed, or a clock set back, falls back to a
// full interval.
func TestIntervalScheduleWithoutAUsableLastBackup(t *testing.T) {
	for name, list := range map[string]func(context.Context) ([]BackupInfo, error){
		"unreachable": func(context.Context) ([]BackupInfo, error) { return nil, errors.New("down") },
		"future": func(context.Context) ([]BackupInfo, error) {
			return []BackupInfo{{Name: "uwas-backup-1.tar.gz", Created: time.Now().Add(1000 * time.Hour)}}, nil
		},
		"no time": func(context.Context) ([]BackupInfo, error) {
			return []BackupInfo{{Name: "uwas-backup-1.tar.gz"}}, nil
		},
	} {
		m := New(config.BackupConfig{Provider: "x"}, logger.New("error", "text"))
		listed := make(chan struct{})
		m.providers["x"] = &listStub{name: "x", list: func(ctx context.Context) ([]BackupInfo, error) {
			defer close(listed)
			return list(ctx)
		}}
		m.ScheduleBackup(100 * time.Hour)
		select {
		case <-listed:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the destination was never asked for its newest backup", name)
		}
		time.Sleep(20 * time.Millisecond)
		if next, ok := waitNext(t, m, time.Now().Add(100*time.Hour)); !ok {
			t.Errorf("%s: next in %v, want a full interval", name, time.Until(next))
		}
		m.Stop()
	}
}
