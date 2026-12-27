package apps

import (
	"net/http"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73171: a field sent empty is cleared ("Empty = auto-detect" for command,
// blank = default for startup_timeout); it used to be ignored behind a 200. A
// field that is absent stays as it is.
func TestUpdateClearsFieldsSentEmpty(t *testing.T) {
	h, mgr := updInvalidSetup(t, "clear", false)
	a, err := mgr.Store().Get("clear")
	if err != nil || a == nil {
		t.Fatal(err)
	}
	a.Description, a.StartupTimeout = "old", 90
	a.Env = &apps.EnvMap{}
	a.Env.Set("K", "v")
	a.Deploy = apps.DeployConfig{GitURL: "https://example.com/r.git", GitBranch: "dev", BuildCmd: "make",
		HealthPath: "/up", BranchFilter: "dev", GitToken: "tok", WebhookSecret: "sec", SSHKeyPath: "/k"}
	if err := mgr.Register(a); err != nil {
		t.Fatal(err)
	}
	get := func() *apps.App {
		t.Helper()
		got, err := mgr.Store().Get("clear")
		if err != nil || got == nil {
			t.Fatal(err)
		}
		return got
	}

	// Control: absent fields stay, given ones are stored.
	if code := updInvalidPut(h, "clear", `{"description":"new","deploy":{"git_branch":"main"}}`); code != http.StatusOK {
		t.Fatalf("control: status %d", code)
	}
	if g := get(); g.Description != "new" || g.Deploy.GitBranch != "main" || g.StartupTimeout != 90 || g.Command == "" ||
		g.Deploy.HealthPath != "/up" || g.Deploy.GitToken != "tok" || g.Env.Len() != 1 {
		t.Fatalf("control: %+v", g)
	}
	t.Log("CONTROL OK")

	if code := updInvalidPut(h, "clear", `{"description":"","startup_timeout":0,"env":{},"deploy":{"git_branch":"","build_cmd":"","health_path":"","branch_filter":""}}`); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	g := get()
	if g.Description != "" || g.StartupTimeout != 0 || g.Env.Len() != 0 || g.Deploy.GitBranch != "" ||
		g.Deploy.BuildCmd != "" || g.Deploy.HealthPath != "" || g.Deploy.BranchFilter != "" {
		t.Errorf("PROBLEM CONFIRMED: fields sent empty were kept: %+v", g)
	}
	if g.Deploy.GitToken != "tok" || g.Deploy.WebhookSecret != "sec" || g.Deploy.SSHKeyPath != "/k" || g.Deploy.GitURL == "" {
		t.Errorf("fields that were not sent changed: %+v", g.Deploy)
	}

	// Deploy-only patch, the webhook form's request.
	if code := updInvalidPut(h, "clear", `{"deploy":{"webhook_secret":""}}`); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if g := get(); g.Deploy.WebhookSecret != "" || g.Deploy.GitToken != "tok" {
		t.Errorf("PROBLEM CONFIRMED: webhook secret kept: %+v", g.Deploy)
	}
}

// Switching a Docker app from a build to an image needs the build context gone:
// while one is stored, every start builds it and the image is not used.
func TestUpdateSwitchesDockerAppFromBuildToImage(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no docker: the app stays disabled
	h, mgr := updInvalidSetup(t, "dk", false)
	if err := mgr.Register(&apps.App{Name: "dk", Runtime: apps.RuntimeDocker, WorkDir: t.TempDir(), Port: 18841, Disabled: true,
		Docker: apps.DockerSpec{ContainerPort: 80, Build: apps.DockerBuild{Context: ".", Dockerfile: "Dockerfile.old"}}}); err != nil {
		t.Fatal(err)
	}
	if code := updInvalidPut(h, "dk", `{"docker":{"image":"nginx:1","build":{"context":"","dockerfile":""}}}`); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	g, err := mgr.Store().Get("dk")
	if err != nil {
		t.Fatal(err)
	}
	if g.Docker.Image != "nginx:1" {
		t.Fatalf("control: image %q", g.Docker.Image)
	}
	if g.Docker.Build.Context != "" || g.Docker.Build.Dockerfile != "" {
		t.Errorf("PROBLEM CONFIRMED: build context kept: %+v", g.Docker.Build)
	}
	// Neither image nor build: refused, nothing stored.
	if code := updInvalidPut(h, "dk", `{"docker":{"image":""}}`); code != http.StatusBadRequest {
		t.Errorf("docker app without image and build: status %d, want 400", code)
	}
}
