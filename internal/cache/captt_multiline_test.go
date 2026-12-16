package cache

import (
	"net/http"
	"testing"
	"time"
)

// F25400: Cache-Control may be split across several header lines; the origin's
// freshness lifetime on a later line must still cap the TTL, and an absurd
// max-age must not wrap around Duration into a tiny positive cap.
func TestCapTTLMultiLineAndOverflow(t *testing.T) {
	hour := time.Hour
	cases := []struct {
		name  string
		lines []string
		want  time.Duration
	}{
		{"single line control", []string{"max-age=60"}, time.Minute},
		{"max-age on second line", []string{"public", "max-age=60"}, time.Minute},
		{"s-maxage on second line wins", []string{"max-age=120", "s-maxage=30"}, 30 * time.Second},
		{"overflowing max-age ignored", []string{"max-age=9223372037"}, hour},
		{"huge max-age ignored", []string{"max-age=99999999999999999999"}, hour},
		// secs*time.Second wraps int64 nanoseconds past ~9.22e9 s; some of
		// those wraps land on a small POSITIVE duration that CapTTL's
		// origin > 0 check would otherwise accept as a freshness cap.
		{"positive-wrap max-age ignored", []string{"max-age=18446744074"}, hour},
		{"positive-wrap max-age ignored 2", []string{"max-age=18446744075"}, hour},
		{"positive-wrap max-age ignored 3", []string{"max-age=36893488148"}, hour},
		{"positive-wrap s-maxage ignored", []string{"s-maxage=18446744074"}, hour},
		{"largest safe max-age still ignored vs 1h", []string{"max-age=9223372036"}, hour},
	}
	for _, c := range cases {
		h := http.Header{}
		for _, l := range c.lines {
			h.Add("Cache-Control", l)
		}
		if got := CapTTL(hour, h); got != c.want {
			t.Errorf("%s: EXPECTED %v ACTUAL %v", c.name, c.want, got)
		}
	}
}
