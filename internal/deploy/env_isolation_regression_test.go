package deploy

import (
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// F72752: docker build must not receive CLI-controlling variables from req.Env.
func TestDockerBuildIsolatesCLIEnv(t *testing.T) {
	origCmd, origWait := runCmdFn, waitForAppFn
	t.Cleanup(func() {
		runCmdFn = origCmd
		waitForAppFn = origWait
	})
	waitForAppFn = func(string, time.Duration) error { return nil }

	var buildEnv map[string]string
	runCmdFn = func(dir string, env map[string]string, name string, args ...string) (string, error) {
		if name == "docker" && len(args) > 0 && args[0] == "build" {
			buildEnv = env
		}
		return "", nil
	}

	m := New(logger.New("error", "text"))
	dir := t.TempDir()
	var log strings.Builder
	err := m.deployDocker(DeployRequest{
		Domain:     "a.com",
		DockerFile: "Dockerfile",
		Env: map[string]string{
			"DOCKER_HOST":   "tcp://127.0.0.1:9999",
			"BUILDKIT_HOST": "tcp://127.0.0.1:9998",
			"LD_PRELOAD":    "/tmp/evil.so",
			"APP_ENV":       "production",
		},
	}, dir, &DeployStatus{}, &log)
	if err != nil {
		t.Fatalf("deployDocker failed: %v", err)
	}
	for _, forbidden := range []string{"DOCKER_HOST", "BUILDKIT_HOST", "LD_PRELOAD"} {
		if _, ok := buildEnv[forbidden]; ok {
			t.Fatalf("docker build CLI env leaked %s=%q", forbidden, buildEnv[forbidden])
		}
	}
	if buildEnv["APP_ENV"] != "production" {
		t.Fatalf("expected non-CLI APP_ENV in buildEnv, got %v", buildEnv)
	}
}
