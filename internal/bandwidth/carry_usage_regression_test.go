package bandwidth

import (
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73804: a renamed site started again at zero, so a blocked one was open.
func TestCarryUsage(t *testing.T) {
	site := func(hosts ...string) (out []config.Domain) {
		for _, h := range hosts {
			out = append(out, config.Domain{Host: h, Bandwidth: config.BandwidthConfig{Enabled: true, MonthlyLimit: 1000, Action: "block"}})
		}
		return out
	}
	fill := func() *Manager {
		m := NewManager(site("old.test", "keep.test"))
		m.Record("old.test", 1500)
		m.Record("keep.test", 10)
		return m
	}
	used := func(m *Manager, host string) int64 {
		if st := m.GetStatus(host); st != nil {
			return st.MonthlyBytes
		}
		return -1
	}

	m := fill()
	m.CarryUsage("old.test", "new.test")
	if m.Record("old.test", 1); used(m, "old.test") != 1501 { // still served under it
		t.Errorf("before the switch: %d", used(m, "old.test"))
	}
	m.UpdateDomains(site("new.test", "keep.test"))
	if used(m, "new.test") != 1501 || !m.IsBlocked("new.test") || used(m, "keep.test") != 10 {
		t.Errorf("after the rename: new %d blocked %v, keep %d", used(m, "new.test"), m.IsBlocked("new.test"), used(m, "keep.test"))
	}
	// The old name belongs to nobody now (F775).
	m.UpdateDomains(site("new.test", "old.test"))
	if used(m, "old.test") != 0 {
		t.Errorf("re-added old name starts at %d", used(m, "old.test"))
	}

	m = fill()
	m.CarryUsage("old.test", "new.test")() // the rename was refused
	m.UpdateDomains(site("old.test", "new.test"))
	if used(m, "old.test") != 1500 || used(m, "new.test") != 0 {
		t.Errorf("after a refused rename: old %d, new %d", used(m, "old.test"), used(m, "new.test"))
	}
	// Only another spelling of the same name.
	m.CarryUsage("old.test", "OLD.test")()
	if used(m, "old.test") != 1500 {
		t.Errorf("after a change of case: %d", used(m, "old.test"))
	}
	m.CarryUsage("absent.test", "x.test")()
}
