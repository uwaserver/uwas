package metrics

import "testing"

func TestDomainStatusClassF73869(t *testing.T) {
	c := New()
	c.RecordDomain("example.test", 599, 0)
	if c.DomainStatsSnapshot()["example.test"]["status_5xx"] != 1 {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	c.RecordDomain("example.test", 600, 0)
	got := c.DomainStatsSnapshot()["example.test"]["status_5xx"]
	t.Log("EXPECTED: 1 5xx response ACTUAL:", got)
	if got != 1 {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
