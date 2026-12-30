package cronjob

import (
	"strings"
	"testing"
)

// F73852: only a variable assignment is no job line (F73866). A job whose
// schedule was edited by hand to a form Add does not write, such as cronie's
// random range, still belongs to its marker: it was no longer listed and
// outlived its site.
func TestHandEditedScheduleStaysManaged(t *testing.T) {
	old, osName := execCommandFn, runtimeGOOS
	defer func() { execCommandFn, runtimeGOOS = old, osName }()
	runtimeGOOS = "linux"
	g := &wsCrontab{}
	execCommandFn = g.command
	for _, schedule := range []string{"0 1 * * *", "0~30 2 * * *", "-*/5 * * * *", "@every_minute"} {
		g.state = "# UWAS managed [a.test] x\n" + schedule + " /bin/job\n"
		if jobs, err := List(); err != nil || len(jobs) != 1 {
			t.Errorf("%q: listed %v, %v", schedule, jobs, err)
		}
		if err := RemoveByDomain("a.test"); err != nil || strings.Contains(g.state, "/bin/job") {
			t.Errorf("%q: outlived its site: %q, %v", schedule, g.state, err)
		}
	}
	for _, env := range []string{`MAILTO=""`, "PATH = /usr/bin:/bin /a b c d e", `"SHELL"=/bin/sh`, "CRON_TZ=Europe/Istanbul"} {
		g.state = "# UWAS managed [a.test] orphan\n" + env + "\n"
		if jobs, err := List(); err != nil || len(jobs) != 0 {
			t.Errorf("%q: listed %v, %v", env, jobs, err)
		}
		if err := RemoveByDomain("a.test"); err != nil || !strings.Contains(g.state, env) {
			t.Errorf("%q: removed: %q, %v", env, g.state, err)
		}
	}
}
