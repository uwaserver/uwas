package bandwidth

import (
	"fmt"
	"sort"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73094: GetAllStatus ranged over the limits map, so GET /api/v1/bandwidth
// answered the same domains in a different order on every call and the rows of
// the Analytics page changed places on each refresh (same defect as F49304).
func TestGetAllStatusOrderIsStable(t *testing.T) {
	var domains []config.Domain
	for i := 0; i < 20; i++ {
		domains = append(domains, config.Domain{Host: fmt.Sprintf("site-%02d.test", (i*7)%20),
			Bandwidth: config.BandwidthConfig{Enabled: true, DailyLimit: 1000}})
	}
	if got := NewManager(domains[:1]).GetAllStatus(); len(got) != 1 || got[0].Host != domains[0].Host {
		t.Fatalf("control: %+v", got)
	}
	m := NewManager(domains)
	if n := len(m.GetAllStatus()); n != 20 {
		t.Fatalf("control: %d statuses, want 20", n)
	}
	t.Log("CONTROL OK")
	unsorted := 0
	for i := 0; i < 50; i++ {
		got := m.GetAllStatus()
		if !sort.SliceIsSorted(got, func(a, b int) bool { return got[a].Host < got[b].Host }) {
			unsorted++
		}
	}
	if unsorted > 0 {
		t.Fatalf("PROBLEM CONFIRMED: EXPECTED: ordered by host; ACTUAL: %d of 50 calls in map order", unsorted)
	}
}
