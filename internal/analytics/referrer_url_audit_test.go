package analytics

import "testing"

func TestReferrerURLF73870(t *testing.T) {
	c := New()
	c.RecordFull("site.test", "/", "192.0.2.1:12", "https://search.test/q", "", 200, 0)
	if c.GetHost("site.test").TopReferrers["search.test"] != 1 {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	c.RecordFull("site.test", "/", "192.0.2.1:12", "//search.test/q", "", 200, 0)
	got := c.GetHost("site.test").TopReferrers["search.test"]
	t.Log("EXPECTED: 2 external referrals ACTUAL:", got)
	if got != 2 {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
