package deploy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73139 (regression): the preflight answer goes to the browser with the
// credentials cleared, but it carried the Docker build args and extra docker
// args, which the app endpoints leave out because they can hold secrets.
func TestPreflightOmitsDockerSecretArgs(t *testing.T) {
	const secret = "npm_s3cret"
	stored := &apps.App{Name: "dk", Runtime: apps.RuntimeDocker}
	stored.Deploy.GitToken = secret
	stored.Docker = apps.DockerSpec{Image: "web:1", ContainerPort: 80, Volumes: []string{"data:/data"},
		Build: apps.DockerBuild{Context: ".", Dockerfile: "Dockerfile.prod", Target: "app"}}
	body := func() string {
		b, err := json.Marshal(appForPreflightResponse(stored))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	got := body()
	for _, want := range []string{"web:1", "data:/data", "Dockerfile.prod", `"target":"app"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("control: %q missing from %s", want, got)
		}
	}
	if strings.Contains(got, secret) {
		t.Fatalf("control: git token sent: %s", got)
	}
	t.Log("CONTROL OK")
	stored.Docker.Build.Args = map[string]string{"NPM_TOKEN": secret}
	stored.Docker.ExtraArgs = []string{"-e", "KEY=" + secret}
	got = body()
	t.Logf("EXPECTED: no build or extra args ACTUAL: %s", got)
	if strings.Contains(got, secret) {
		t.Fatal("PROBLEM CONFIRMED: the preflight answer carries Docker args that can hold secrets")
	}
	if stored.Docker.Build.Args["NPM_TOKEN"] != secret || len(stored.Docker.ExtraArgs) != 2 {
		t.Fatal("the stored definition was changed")
	}
}
