package apps

// Regression test for #138 / #179: GET /apps/{name} returned the definition
// without runtime/command/port/docker/etc., so the edit form opened empty and
// the create banner read "listening on port undefined". Deploy secrets, build
// args and extra args must still be left out, and saving the edit form back
// must not drop the stored build args/target.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

func TestGetReturnsFullDefinitionWithoutSecrets(t *testing.T) {
	mgr := apps.NewManager(apps.NewStore(t.TempDir()), nil)
	a := &apps.App{Name: "full", Description: "demo", Runtime: apps.RuntimeDocker, Port: 18179,
		Ports: []int{18180}, Disabled: true, Env: apps.EnvFromPairs("A", "1"),
		Docker: apps.DockerSpec{Image: "img:1", ContainerPort: 80, Volumes: []string{"data:/data"}, ExtraArgs: []string{"--memory=256m"},
			Build: apps.DockerBuild{Context: ".", Dockerfile: "Dockerfile", Target: "prod", Args: map[string]string{"K": "v"}}},
		Deploy: apps.DeployConfig{GitURL: "https://example.com/r.git", GitToken: "tok", WebhookSecret: "whs", SSHKeyPath: "/k"}}
	if err := mgr.Register(a); err != nil {
		t.Fatalf("register: %v", err)
	}
	h := New(&updInvalidDeps{mgr: mgr})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/apps/full", nil)
	req.SetPathValue("name", "full")
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		App apps.App `json:"app"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := resp.App
	if got.Description != "demo" || got.Runtime != apps.RuntimeDocker || got.Port != 18179 ||
		len(got.Ports) != 1 || got.Ports[0] != 18180 || !got.Disabled || got.CreatedAt.IsZero() {
		t.Fatalf("missing top-level fields: %+v", got)
	}
	if got.Docker.Image != "img:1" || got.Docker.ContainerPort != 80 || len(got.Docker.Volumes) != 1 ||
		got.Docker.Build.Context != "." || got.Docker.Build.Target != "prod" {
		t.Fatalf("missing docker fields: %+v", got.Docker)
	}
	if got.Docker.Build.Args != nil || got.Docker.ExtraArgs != nil {
		t.Fatalf("build args / extra args leaked: %+v", got.Docker)
	}
	if got.Deploy.GitURL == "" || got.Deploy.GitToken != "" || got.Deploy.WebhookSecret != "" || got.Deploy.SSHKeyPath != "" {
		t.Fatalf("deploy secrets not redacted: %+v", got.Deploy)
	}

	// The copy must not alias the source definition.
	out := appDefinitionForResponse(a)
	out.Ports[0] = 1
	out.Docker.Volumes[0] = "x"
	out.Env.Set("A", "x")
	if a.Ports[0] != 18180 || a.Docker.Volumes[0] != "data:/data" || a.Env.Get("A") != "1" {
		t.Fatalf("response copy aliases source: %+v", a)
	}

	// The edit form sends back only build context/dockerfile (as in GET).
	body := `{"runtime":"docker","disabled":true,"docker":{"image":"img:1","container_port":80,"build":{"context":".","dockerfile":"Dockerfile"}}}`
	if code := updInvalidPut(h, "full", body); code != http.StatusOK {
		t.Fatalf("put code=%d", code)
	}
	def, _ := mgr.Store().Get("full")
	if def == nil || def.Docker.Build.Target != "prod" || def.Docker.Build.Args["K"] != "v" {
		t.Fatalf("EXPECTED build target prod args K=v kept; ACTUAL %+v", def)
	}
}
