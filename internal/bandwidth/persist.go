package bandwidth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// savedUsage is what the state file keeps of one domain. Whether it is blocked
// is not stored: that follows from the counters and the current limits.
type savedUsage struct {
	MonthlyBytes int64     `json:"monthly_bytes"`
	DailyBytes   int64     `json:"daily_bytes"`
	LastReset    time.Time `json:"last_reset"`
	DailyReset   time.Time `json:"daily_reset"`
}

// SetPath makes the counters survive restarts: it takes over those stored at
// path, and Save writes there from now on (F73832). Call it before requests are
// recorded. Domains no longer configured are left out, as in UpdateDomains.
// After an error reading an existing file nothing is ever written over it; one
// that is damaged is reported and replaced by the next save.
func (m *Manager) SetPath(path string) error {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	m.path, m.saved = "", nil

	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("counters are not kept over restarts: %w", err)
	}
	m.path = path
	if err != nil {
		return nil
	}
	var stored map[string]*savedUsage
	if err := json.Unmarshal(data, &stored); err != nil {
		return fmt.Errorf("%s is damaged, counters start at zero: %w", path, err)
	}
	m.saved = data

	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for key, in := range stored {
		if in == nil || !m.configured[key] {
			continue
		}
		usage := &DomainUsage{LastReset: in.LastReset, DailyReset: in.DailyReset}
		usage.MonthlyBytes.Store(max(in.MonthlyBytes, 0))
		usage.DailyBytes.Store(max(in.DailyBytes, 0))
		// A window that starts in the future (the clock was wrong) would last
		// that much longer.
		if usage.LastReset.After(now) {
			usage.LastReset = now
		}
		if usage.DailyReset.After(now) {
			usage.DailyReset = now
		}
		if limit, ok := m.limits[key]; ok {
			rollover(usage, limit, now)
			evaluate(usage, limit)
		}
		m.usage[key] = usage
	}
	return nil
}

// Save writes the counters to the path given to SetPath if they changed.
func (m *Manager) Save() error {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	if m.path == "" {
		return nil
	}
	out := make(map[string]savedUsage)
	m.mu.RLock()
	for key, usage := range m.usage {
		usage.mu.Lock()
		out[key] = savedUsage{
			MonthlyBytes: usage.MonthlyBytes.Load(),
			DailyBytes:   usage.DailyBytes.Load(),
			LastReset:    usage.LastReset,
			DailyReset:   usage.DailyReset,
		}
		usage.mu.Unlock()
	}
	m.mu.RUnlock()
	if len(out) == 0 && m.saved == nil {
		return nil // no site has a limit: no file
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	if bytes.Equal(data, m.saved) {
		return nil
	}
	if err := writeFileAtomic(m.path, data); err != nil {
		return err
	}
	m.saved = data
	return nil
}

// SaveEvery saves at every interval until ctx ends. A failure that repeats is
// reported once.
func (m *Manager) SaveEvery(ctx context.Context, interval time.Duration, report func(error)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			err := m.Save()
			if err != nil && !failing {
				report(err)
			}
			failing = err != nil
		}
	}
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".bandwidth-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data) // CreateTemp made it 0600
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
