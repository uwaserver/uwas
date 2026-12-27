package deploy

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73207 (regression): "Empty build command uses auto-detect" says the Deploy
// form, but an empty build_cmd in the request ran the stored command.
func TestDeployHonoursEmptiedBuildCommand(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	url, _ := newServedRepo(t, "v1")
	deploy := func(fields string) string {
		store := apps.NewStore(t.TempDir())
		store.DataRoot = t.TempDir()
		if err := store.Save(&apps.App{Name: "demo", Runtime: apps.RuntimeNode, Command: "true",
			Deploy: apps.DeployConfig{GitURL: url, GitBranch: "main", BuildCmd: "echo stored-build"}}); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/apps/demo/deploy", strings.NewReader(`{"git_url":"`+url+`"`+fields+`}`))
		r.SetPathValue("name", "demo")
		rec := httptest.NewRecorder()
		New(&branchFilterDeps{mgr: apps.NewManager(store, nil)}).Deploy(rec, r)
		if !strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Fatalf("deploy: %s", rec.Body)
		}
		if a, _ := store.Get("demo"); a == nil || a.Deploy.BuildCmd != "echo stored-build" {
			t.Fatalf("a one-off value was stored: %+v", a)
		}
		return rec.Body.String()
	}
	if got := deploy(""); !strings.Contains(got, "stored-build") {
		t.Fatalf("control: an absent build_cmd keeps the stored one: %s", got)
	}
	if got := deploy(`,"build_cmd":"echo other"`); strings.Contains(got, "stored-build") || !strings.Contains(got, "echo other") {
		t.Fatalf("control: a one-off build_cmd: %s", got)
	}
	t.Log("CONTROL OK")
	got := deploy(`,"build_cmd":""`)
	ran := strings.Contains(got, "stored-build")
	t.Logf("EXPECTED: stored command runs=false ACTUAL: %v", ran)
	if ran {
		t.Error("PROBLEM CONFIRMED")
	}
}
