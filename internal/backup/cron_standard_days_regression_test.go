package backup

import (
	"os"
	"os/exec"
	"testing"
	"testing/synctest"
	"time"
)

// F73856 (F72927), F73889: the backup cron runs on the days the system's cron
// runs on. "*/n" counts from the first value of its field, so days and months
// from 1; it counted from 0 (days 2, 4, 6…). And a day field that begins with
// "*" is not a restriction: the other day field has to match as well.
func TestCronDaysFollowStandardCron(t *testing.T) {
	// A child process, because TZ must be set before anything reads the time.
	if os.Getenv("UWAS_CRON_DAYS_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCronDaysFollowStandardCron$", "-test.timeout=60s")
		cmd.Env = append(os.Environ(), "TZ=UTC", "UWAS_CRON_DAYS_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	for _, c := range []struct {
		expr string
		want []string // the runs after Tuesday 2030-01-01 01:00
	}{
		{"0 3 * * *", []string{"01-01 03:00", "01-02 03:00", "01-03 03:00"}},
		{"0 3 */2 * *", []string{"01-01 03:00", "01-03 03:00", "01-05 03:00"}},
		{"0 3 */10 * *", []string{"01-01 03:00", "01-11 03:00", "01-21 03:00", "01-31 03:00", "02-01 03:00"}},
		{"0 3 1 */3 *", []string{"01-01 03:00", "04-01 03:00", "07-01 03:00", "10-01 03:00"}},
		{"0 3 */15,20 * *", []string{"01-01 03:00", "01-16 03:00", "01-20 03:00", "01-31 03:00"}},
		// Minutes, hours and weekdays begin at 0.
		{"*/25 */12 * * *", []string{"01-01 12:00", "01-01 12:25", "01-01 12:50", "01-02 00:00"}},
		{"0 3 * * */3", []string{"01-02 03:00", "01-05 03:00", "01-06 03:00"}},
		// One day field begins with "*": both have to match.
		{"0 3 */1 * 1", []string{"01-07 03:00", "01-14 03:00"}},
		{"0 0 13 * */2", []string{"01-13 00:00", "04-13 00:00"}},
		// Both name days: either is enough.
		{"0 3 13 * 5", []string{"01-04 03:00", "01-11 03:00", "01-13 03:00"}},
	} {
		synctest.Test(t, func(t *testing.T) {
			time.Sleep(time.Until(time.Date(2030, time.January, 1, 1, 0, 0, 0, time.UTC)))
			for _, want := range c.want {
				next := nextCronRun(c.expr)
				if got := next.Format("01-02 15:04"); got != want {
					t.Errorf("%s: next run %s, want %s", c.expr, got, want)
					return
				}
				time.Sleep(time.Until(next))
			}
		})
	}
}
