package cronjob

import (
	"fmt"
	"slices"
	"testing"
)

// F73227: the monitor list came in map order, so its rows (each with a Run
// button) changed places on every refresh.
func TestStatusOrderIsStable(t *testing.T) {
	order := func(st []JobStatus) (out []string) {
		for _, s := range st {
			out = append(out, s.Domain+" "+s.Command)
		}
		return out
	}
	one := NewMonitor("")
	one.RecordExecution(ExecutionRecord{Domain: "a.example", Command: "/bin/true"})
	if got := order(one.GetAllStatus()); len(got) != 1 {
		t.Fatalf("control: %v", got)
	}
	t.Log("CONTROL OK")

	m := NewMonitor("")
	for i := range 8 {
		for _, d := range []string{"b.example", "a.example"} {
			m.RecordExecution(ExecutionRecord{Domain: d, Command: fmt.Sprintf("/bin/job%d", i)})
		}
	}
	bad := 0
	for range 50 {
		all, dom := order(m.GetAllStatus()), order(m.GetDomainStatus("a.example"))
		if len(all) != 16 || len(dom) != 8 {
			t.Fatalf("lengths %d %d", len(all), len(dom))
		}
		if !slices.IsSorted(all) || !slices.IsSorted(dom) {
			bad++
		}
	}
	t.Logf("EXPECTED: 0 of 50 reads out of order\nACTUAL: %d", bad)
	if bad > 0 {
		t.Fatal("PROBLEM CONFIRMED: the job list order changes between reads")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
