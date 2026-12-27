package cronjob

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// withCrontab answers `crontab -l` with list and an installation with stderr
// and exit code.
func withCrontab(t *testing.T, list, stderr string, code int) {
	t.Helper()
	origGOOS, origCmd := runtimeGOOS, execCommandFn
	t.Cleanup(func() { runtimeGOOS, execCommandFn = origGOOS, origCmd })
	runtimeGOOS = "linux"
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		if len(args) > 0 && args[0] == "-l" {
			return fakeExecCommand(list, 0)(name, args...)
		}
		return fakeExecCommandWithStderr("", stderr, code)(name, args...)
	}
}

// F73072: crontab refuses a value validateSchedule lets through ("0 99 * * *").
// Its explanation was dropped: the panel showed "exit status 1" as a server error.
func TestAddReportsWhyCrontabRefusedTheJob(t *testing.T) {
	job := Job{Schedule: "0 99 * * *", Command: "/bin/true", Domain: "a.test"}
	withCrontab(t, "", "", 0)
	if err := Add(Job{Schedule: "0 9 * * *", Command: "/bin/true"}); err != nil {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK")

	withCrontab(t, "", "\"/tmp/x\":2: bad hour\nerrors in crontab file, can't install.\n", 1)
	err := Add(job)
	t.Logf("EXPECTED: invalid job, \"bad hour\"\nACTUAL: %v (invalid=%v)", err, errors.Is(err, ErrInvalidJob))
	if err == nil || !strings.Contains(err.Error(), "bad hour") || !errors.Is(err, ErrInvalidJob) {
		t.Fatal("PROBLEM CONFIRMED: crontab's reason is lost")
	}

	// A failure that is not about the job stays a server error, with its reason.
	withCrontab(t, "", "/var/spool/cron: mkstemp: Permission denied\n", 1)
	if err := Add(job); err == nil || errors.Is(err, ErrInvalidJob) || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("host failure = %v (invalid=%v)", err, errors.Is(err, ErrInvalidJob))
	}
}

// F73073: a host without a crontab program has no jobs, as RenameDomain already
// assumes; deleting a domain with cleanup there always ended in an error.
func TestRemoveByDomainWithoutCrontabProgram(t *testing.T) {
	withCrontab(t, "", "", 0)
	if err := RemoveByDomain("a.test"); err != nil {
		t.Fatalf("control: %v", err)
	}
	execCommandFn = fakeExecCommandWithStderr("", "cannot open spool", 1)
	if err := RemoveByDomain("a.test"); err == nil {
		t.Fatal("control: an unreadable crontab must be reported")
	}
	t.Log("CONTROL OK")
	execCommandFn = func(string, ...string) *exec.Cmd { return exec.Command("uwas-no-such-crontab-program") }
	err := RemoveByDomain("a.test")
	t.Logf("EXPECTED: <nil>\nACTUAL: %v", err)
	if err != nil {
		t.Fatal("PROBLEM CONFIRMED: no crontab program reported as a failed cleanup")
	}
	if err := Add(Job{Schedule: "@daily", Command: "/bin/true"}); err == nil {
		t.Fatal("adding a job without a crontab program must fail")
	}
}
