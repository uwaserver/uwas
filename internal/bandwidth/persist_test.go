package bandwidth

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

func limited(host, action string) config.Domain {
	return config.Domain{Host: host, Bandwidth: config.BandwidthConfig{Enabled: true, MonthlyLimit: 100, DailyLimit: 50, Action: action}}
}

func mustSetPath(t *testing.T, m *Manager, path string) {
	t.Helper()
	if err := m.SetPath(path); err != nil {
		t.Fatal(err)
	}
}

func TestCountersSurviveRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "bandwidth.json")
		domains := []config.Domain{limited("a.test", "block"), limited("a.test:8443", "alert"), limited("gone.test", "block")}
		m := NewManager(domains)
		mustSetPath(t, m, path)
		m.Record("a.test", 60)
		m.Record("a.test:8443", 7)
		m.Record("gone.test", 60)
		if err := m.Save(); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm()&0o077 != 0 {
			t.Fatalf("state file: %v %v", fi, err)
		}

		time.Sleep(time.Hour)
		// gone.test was removed from the configuration while UWAS was stopped.
		m = NewManager(domains[:2])
		mustSetPath(t, m, path)
		if st := m.GetStatus("a.test"); st.MonthlyBytes != 60 || st.DailyBytes != 60 || !st.Blocked {
			t.Errorf("a.test after a restart: %+v", st)
		}
		if st := m.GetStatus("a.test:8443"); st.MonthlyBytes != 7 || st.Blocked {
			t.Errorf("a.test:8443 after a restart: %+v", st)
		}
		m.UpdateDomains(domains)
		if st := m.GetStatus("gone.test"); st.MonthlyBytes != 0 || st.Blocked {
			t.Errorf("a removed site gave its usage to its successor: %+v", st)
		}

		// The day ended while UWAS was stopped, the month did not.
		time.Sleep(24 * time.Hour)
		m = NewManager(domains)
		mustSetPath(t, m, path)
		if st := m.GetStatus("a.test"); st.MonthlyBytes != 60 || st.DailyBytes != 0 || st.Blocked {
			t.Errorf("a.test a day later: %+v", st)
		}
	})
}

// The usage of a site whose limit is switched off is kept, as over a reload.
func TestCountersOfDisabledLimitSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bandwidth.json")
	on := []config.Domain{limited("a.test", "block")}
	off := []config.Domain{{Host: "a.test"}}
	m := NewManager(on)
	mustSetPath(t, m, path)
	m.Record("a.test", 60)
	m.UpdateDomains(off)
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	m = NewManager(off)
	mustSetPath(t, m, path)
	m.UpdateDomains(on)
	if st := m.GetStatus("a.test"); st.MonthlyBytes != 60 || !st.Blocked {
		t.Errorf("got %+v", st)
	}
}

func TestDamagedAndUnreadableState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bandwidth.json")
	domains := []config.Domain{limited("a.test", "block")}
	if err := os.WriteFile(path, []byte(`{"a.test":`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(domains)
	if err := m.SetPath(path); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("damaged file: %v", err)
	}
	m.Record("a.test", 5)
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	m = NewManager(domains)
	mustSetPath(t, m, path)
	if st := m.GetStatus("a.test"); st.MonthlyBytes != 5 {
		t.Errorf("a damaged file is not replaced: %+v", st)
	}

	// Odd values must neither lift a limit nor stretch a window.
	odd := `{"a.test":{"monthly_bytes":-9,"daily_bytes":3,"last_reset":"2999-01-01T00:00:00Z","daily_reset":"2999-01-01T00:00:00Z"},"x":null}`
	if err := os.WriteFile(path, []byte(odd), 0o600); err != nil {
		t.Fatal(err)
	}
	m = NewManager(domains)
	mustSetPath(t, m, path)
	if st := m.GetStatus("a.test"); st.MonthlyBytes != 0 || st.DailyBytes != 3 || st.LastReset.After(time.Now()) || st.DailyReset.After(time.Now()) {
		t.Errorf("odd values: %+v", st)
	}

	// A directory cannot be read as a file: nothing is written later either.
	if err := m.SetPath(dir); err == nil {
		t.Fatal("unreadable state accepted")
	}
	if err := m.Save(); err != nil {
		t.Fatalf("saved over unreadable state: %v", err)
	}
}

func TestNoStateFileWithoutLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bandwidth.json")
	m := NewManager([]config.Domain{{Host: "a.test"}})
	mustSetPath(t, m, path)
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("state file written without any limit: %v", err)
	}
}

func TestSaveEvery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "later")
		path := filepath.Join(dir, "bandwidth.json")
		m := NewManager([]config.Domain{limited("a.test", "block")})
		mustSetPath(t, m, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var reports atomic.Int32
		go m.SaveEvery(ctx, time.Minute, func(error) { reports.Add(1) })

		time.Sleep(5*time.Minute + time.Second) // the directory is missing
		if n := reports.Load(); n != 1 {
			t.Errorf("%d reports of one lasting failure, want 1", n)
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		m.Record("a.test", 60)
		time.Sleep(time.Minute)
		synctest.Wait()
		first, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if again, err := os.Stat(path); err != nil || !os.SameFile(first, again) {
			t.Error("unchanged counters were written again")
		}
		if left, _ := os.ReadDir(dir); len(left) != 1 {
			t.Errorf("left behind: %v", left)
		}
	})
}
