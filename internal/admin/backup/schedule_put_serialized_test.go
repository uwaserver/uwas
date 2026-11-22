package backup

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// heldPersistDeps holds the first PersistBackupSchedule call until released and
// records the last persisted schedule.
type heldPersistDeps struct {
	roundTripDeps
	mu        sync.Mutex
	calls     int
	persisted string
	inFirst   chan struct{}
	release   chan struct{}
}

func (d *heldPersistDeps) PersistBackupSchedule(schedule string, _ int) error {
	d.mu.Lock()
	d.calls++
	first := d.calls == 1
	d.mu.Unlock()
	if first {
		close(d.inFirst)
		<-d.release
	}
	d.mu.Lock()
	d.persisted = schedule
	d.mu.Unlock()
	return nil
}

// parkedOnSchedulePutLock reports a goroutine waiting on a mutex inside
// SchedulePut (not the one held in PersistBackupSchedule).
func parkedOnSchedulePutLock() bool {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	for _, g := range strings.Split(string(buf[:n]), "\n\n") {
		if strings.Contains(g, "sync.(*Mutex).Lock") && strings.Contains(g, "(*Handler).SchedulePut") && !strings.Contains(g, "PersistBackupSchedule") {
			return true
		}
	}
	return false
}

// Two overlapping schedule PUTs must leave the persisted schedule (used at the
// next start) equal to the live one: request A applied 1h and was persisting
// when request B applied and persisted 2h; A's late persist then wrote 1h while
// 2h kept running (F69500).
func TestSchedulePutOverlappingRequestsPersistLiveSchedule(t *testing.T) {
	mgr := backup.New(config.BackupConfig{Enabled: true, Local: config.BackupLocalConfig{Path: t.TempDir()}, Keep: 7}, logger.New("error", "text"))
	t.Cleanup(func() { mgr.ScheduleBackup(0) })
	d := &heldPersistDeps{roundTripDeps: roundTripDeps{mgr: mgr}, inFirst: make(chan struct{}), release: make(chan struct{})}
	h := New(d)
	put := func(iv string) int {
		rec := httptest.NewRecorder()
		h.SchedulePut(rec, httptest.NewRequest(http.MethodPut, "/api/v1/backups/schedule", strings.NewReader(`{"enabled":true,"interval":"`+iv+`"}`)))
		return rec.Code
	}

	aDone, bDone := make(chan int, 1), make(chan int, 1)
	go func() { aDone <- put("1h") }()
	<-d.inFirst
	go func() { bDone <- put("2h") }()
	bCode, bEarly := 0, false
	for !bEarly && !parkedOnSchedulePutLock() {
		select {
		case bCode = <-bDone:
			bEarly = true
		default:
			runtime.Gosched()
		}
	}
	close(d.release)
	aCode := <-aDone
	if !bEarly {
		bCode = <-bDone
	}
	if aCode != http.StatusOK || bCode != http.StatusOK {
		t.Fatalf("status A=%d B=%d, want 200/200", aCode, bCode)
	}

	live, err := parseScheduleInterval(mgr.ScheduleDetail().Interval)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := time.ParseDuration(d.persisted)
	if err != nil {
		t.Fatalf("persisted %q: %v", d.persisted, err)
	}
	if live != persisted {
		t.Fatalf("live schedule %v but persisted %v: the next start would run a different schedule", live, persisted)
	}
}
