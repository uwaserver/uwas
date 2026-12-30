package cronjob

import (
	"errors"
	"strings"
	"testing"
)

var _ = errors.Is

func TestManagedLineF73865(t *testing.T) {

	old, osName := execCommandFn, runtimeGOOS
	defer func() { execCommandFn = old; runtimeGOOS = osName }()
	runtimeGOOS = "linux"
	g := &wsCrontab{}
	execCommandFn = g.command

	g.state = "# UWAS managed [a.test] real\n0 1 * * * /bin/true\n"
	control, err := List()
	if err != nil || len(control) != 1 {
		t.Fatal("control", err, control)
	}
	t.Log("CONTROL OK")
	g.state += "# UWAS managed-by-operator\n0 2 * * * /bin/echo manual\n"
	jobs, err := List()
	if err != nil {
		t.Fatal(err)
	}
	t.Log("EXPECTED: 1 managed job ACTUAL:", len(jobs))
	if len(jobs) != 1 {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")

}
func TestManagedLineF73866(t *testing.T) {

	old, osName := execCommandFn, runtimeGOOS
	defer func() { execCommandFn = old; runtimeGOOS = osName }()
	runtimeGOOS = "linux"
	g := &wsCrontab{}
	execCommandFn = g.command

	g.state = "# UWAS managed [a.test] real\n0 1 * * * /bin/true\nMAILTO=operator@example.test\n"
	if err := RemoveByDomain("a.test"); err != nil || !strings.Contains(g.state, "MAILTO=") {
		t.Fatal("control", err, g.state)
	}
	t.Log("CONTROL OK")
	g.state = "# UWAS managed [a.test] orphan\nMAILTO=operator@example.test\n0 2 * * * /bin/echo manual\n"
	if err := RemoveByDomain("a.test"); err != nil {
		t.Fatal(err)
	}
	got := strings.Contains(g.state, "MAILTO=operator@example.test")
	t.Log("EXPECTED: environment assignment retained ACTUAL:", got, g.state)
	if !got {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")

}
func TestManagedLineF73867(t *testing.T) {

	old, osName := execCommandFn, runtimeGOOS
	defer func() { execCommandFn = old; runtimeGOOS = osName }()
	runtimeGOOS = "linux"
	g := &wsCrontab{}
	execCommandFn = g.command

	control := Job{Schedule: "0 1 * * *", Command: "/bin/echo control"}
	if err := Add(control); err != nil {
		t.Fatal(err)
	}
	if err := Add(control); err == nil {
		t.Fatal("duplicate control accepted")
	}
	t.Log("CONTROL OK")
	j := Job{Schedule: "0 2 * * *", Command: "/bin/echo '# UWAS managed'"}
	if err := Add(j); err != nil {
		t.Fatal(err)
	}
	err := Add(j)
	t.Log("EXPECTED: duplicate error ACTUAL:", err, "copies:", strings.Count(g.state, j.Command))
	if err == nil {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")

}
