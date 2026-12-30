package backup

import (
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73848: a schedule switched off while its backup ran made another one when
// the next was already due: of the two ready cases select takes either.
func TestCancelledScheduleRunsNoFurtherBackup(t *testing.T) {
	extra := 0
	for i := 0; i < 30; i++ {
		m := New(config.BackupConfig{Local: config.BackupLocalConfig{Path: t.TempDir()}}, logger.New("error", "text"))
		runs, release := make(chan struct{}, 100), make(chan struct{})
		m.SetOnBackup(func(*BackupInfo, error) {
			runs <- struct{}{}
			<-release
		})
		m.ScheduleBackup(time.Millisecond)
		<-runs // control: the schedule runs
		m.Stop()
		time.Sleep(2 * time.Millisecond) // the next backup is due now
		close(release)
		select {
		case <-runs:
			extra++
		case <-time.After(60 * time.Millisecond):
		}
	}
	if extra > 0 {
		t.Errorf("%d of 30 cancelled schedules made another backup", extra)
	}
}
