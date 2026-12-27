package admin

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73137 (regression): without systemd a self-update re-executes UWAS. The app
// processes were left running, untracked and holding their ports, next to the
// ones the new image starts.
func TestSelfUpdateReexecStopsApps(t *testing.T) {
	s := appTestServer(t)
	t.Cleanup(func() { s.appsMgr.StopAll() })
	stubSelfUpdate(t, nil)
	registerApp(t, s, &apps.App{Name: "worker", Runtime: apps.RuntimeCustom, Command: "sleep 4896"})
	if err := s.appsMgr.Start("worker"); err != nil {
		t.Fatal(err)
	}
	var duringExec, afterFailedExec bool
	done := make(chan struct{})
	orig := restartSelfFn
	t.Cleanup(func() { restartSelfFn = orig })
	restartSelfFn = func(beforeExec func() func()) error {
		defer close(done)
		undo := beforeExec()
		duringExec = s.appsMgr.Get("worker").Running
		undo()
		afterFailedExec = s.appsMgr.Get("worker").Running
		return nil
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/system/update", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("restart never ran")
	}
	if duringExec || !afterFailedExec {
		t.Fatalf("app running at exec = %v (want false), after a failed exec = %v (want true)", duringExec, afterFailedExec)
	}
}
