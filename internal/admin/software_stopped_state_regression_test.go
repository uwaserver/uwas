package admin

import (
	"strings"
	"testing"
)

// f7337xDocker answers "ps -q" with one container, as Compose 1.x does also for a
// stopped one, and "inspect" with its state.
func f7337xDocker(t *testing.T, state string) *[]string {
	return fakeSoftwareDocker(t, func(call string) string {
		switch {
		case strings.Contains(call, " ps -q"):
			return "echo c1"
		case strings.Contains(call, "docker inspect"):
			return "echo " + state
		}
		return "true"
	})
}

// F73374: Compose 1.x, which UWAS installs where the plugin has no package, also
// lists stopped containers, and either version lists one that keeps crashing.
// Both were shown as "running".
func TestSoftwareStatusLooksAtContainerState(t *testing.T) {
	inst := softwareInstanceForTest(t, "kuma")
	for _, tc := range []struct{ state, want string }{
		{"running", "running"}, {"exited", "stopped"}, {"restarting", "restarting"}, {"created", "stopped"},
		{"nonsense", "running"}, // docker cannot say: as before
	} {
		f7337xDocker(t, tc.state)
		if got := softwareComposeStatus(inst); got != tc.want {
			t.Errorf("PROBLEM CONFIRMED: container %s: EXPECTED %s ACTUAL %s", tc.state, tc.want, got)
		} else if tc.state == "running" {
			t.Log("CONTROL OK")
		}
	}
}

// F73376: "Update all" started software the operator had stopped.
func TestSoftwareUpdateLeavesStoppedSoftwareStopped(t *testing.T) {
	inst := softwareInstanceForTest(t, "kuma")
	calls := f7337xDocker(t, "running")
	if _, err := updateSoftwareInstance(inst); err != nil || !hasCall(*calls, " up -d") {
		t.Fatalf("control: %v %v", err, *calls)
	}
	t.Log("CONTROL OK")
	calls = f7337xDocker(t, "exited")
	if _, err := updateSoftwareInstance(inst); err != nil {
		t.Fatal(err)
	}
	if hasCall(*calls, " up -d") || !hasCall(*calls, " pull") || !hasCall(*calls, " up --no-start") {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED pull and up --no-start ACTUAL %q", *calls)
	}
}

// F73375: n8n 1.0 removed basic auth (docs.n8n.io/1-0-migration-checklist,
// "Mandatory owner account"), so the login the panel handed out never worked.
func TestSoftwareN8NHasNoDeadLogin(t *testing.T) {
	env := map[string]string{}
	if err := fillSoftwareSecrets("minio", env); err != nil || env["MINIO_ROOT_PASSWORD"] == "" {
		t.Fatalf("control: %v %v", env, err)
	}
	t.Log("CONTROL OK")
	env = map[string]string{}
	if err := fillSoftwareSecrets("n8n", env); err != nil {
		t.Fatal(err)
	}
	tpl := findSoftwareTemplate("n8n")
	doc := tpl.compose(softwareInstallRequest{Name: "n", HostPort: 5678, Env: env}, *tpl)
	if len(env) != 0 || len(tpl.Env) != 0 || strings.Contains(doc, "BASIC_AUTH") {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED no basic auth login ACTUAL generated %v, defaults %v\n%s", env, tpl.Env, doc)
	}
}
