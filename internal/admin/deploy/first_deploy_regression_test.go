package deploy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73134 (regression): creating an app without a Git URL puts the demo files in
// its work dir, and the first Git deploy then refused the directory because it
// "already contains files". Untouched demo files are UWAS's own and give way;
// anything the operator put there still stops the deploy.
func TestDeployReplacesUntouchedDemo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	url, _ := newServedRepo(t, "v1")
	scaffolded := func() *apps.App {
		def := &apps.App{Name: "demo", Runtime: apps.RuntimeNode, WorkDir: filepath.Join(t.TempDir(), "app")}
		if ok, err := apps.ScaffoldDemo(def); err != nil || !ok {
			t.Fatalf("scaffold: %v %v", ok, err)
		}
		return def
	}
	deploy := func(def *apps.App, gitURL string) error {
		var log strings.Builder
		return runDeployCore(context.Background(), def, gitURL, "main", "none", "", "", nil, &log)
	}

	for name, change := range map[string]string{"index.js": "// mine", "extra.txt": "mine"} {
		def := scaffolded()
		p := filepath.Join(def.WorkDir, name)
		if err := os.WriteFile(p, []byte(change), 0o644); err != nil {
			t.Fatal(err)
		}
		err := deploy(def, url)
		got, _ := os.ReadFile(p)
		if err == nil || string(got) != change {
			t.Fatalf("control: operator's %s must stop the deploy and stay: err=%v content=%q", name, err, got)
		}
	}
	t.Log("CONTROL OK")

	def := scaffolded()
	err := deploy(def, url)
	t.Logf("EXPECTED: deploy over the untouched demo works ACTUAL: %v", err)
	if err != nil {
		t.Fatalf("PROBLEM CONFIRMED: first Git deploy of a panel-created app fails: %v", err)
	}
	if got := readVersion(t, def.WorkDir); got != "v1" {
		t.Fatalf("version = %q", got)
	}

	// A failed clone must not leave the app without anything to run.
	def = scaffolded()
	if err := deploy(def, url+"-missing"); err == nil {
		t.Fatal("clone of a missing repository succeeded")
	}
	if _, err := os.Stat(filepath.Join(def.WorkDir, "index.js")); err != nil {
		t.Fatalf("demo not restored after a failed clone: %v", err)
	}
}

// F73135 (regression): the webhook answers "run /deploy first" for an app
// without a stored Git source, and DeployConfig says the first manual deploy
// fills it in, but nothing stored it: the webhook kept answering 409.
func TestFirstDeployStoresGitSourceForWebhook(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	url, _ := newServedRepo(t, "v1")
	const secret = "s3cret-s3cret-s3cret"
	setup := func(stored string) (*Handler, *apps.Store) {
		store := apps.NewStore(t.TempDir())
		store.DataRoot = t.TempDir()
		if err := store.Save(&apps.App{Name: "demo", Runtime: apps.RuntimeNode, Command: "true",
			Deploy: apps.DeployConfig{GitURL: stored, WebhookSecret: secret}}); err != nil {
			t.Fatal(err)
		}
		return New(&branchFilterDeps{mgr: apps.NewManager(store, nil)}), store
	}
	post := func(h *Handler, body string) string {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/apps/demo/deploy", strings.NewReader(body))
		r.SetPathValue("name", "demo")
		rec := httptest.NewRecorder()
		h.Deploy(rec, r)
		return rec.Body.String()
	}
	stored := func(s *apps.Store) apps.DeployConfig {
		a, err := s.Get("demo")
		if err != nil || a == nil {
			t.Fatalf("get: %v", err)
		}
		return a.Deploy
	}

	// A one-off override of a configured source is not stored (F66001).
	h, store := setup("https://example.com/configured.git")
	if resp := post(h, `{"git_url":"`+url+`","git_branch":"main","build_cmd":"none"}`); !strings.Contains(resp, `"ok":true`) {
		t.Fatalf("control deploy: %s", resp)
	}
	if got := stored(store).GitURL; got != "https://example.com/configured.git" {
		t.Fatalf("control: configured git_url became %q", got)
	}
	// Neither is the source of a deploy that failed.
	h, store = setup("")
	if resp := post(h, `{"git_url":"`+url+`-missing","build_cmd":"none"}`); !strings.Contains(resp, `"ok":false`) {
		t.Fatalf("control failing deploy: %s", resp)
	}
	if got := stored(store).GitURL; got != "" {
		t.Fatalf("control: failed deploy stored %q", got)
	}
	t.Log("CONTROL OK")

	if resp := post(h, `{"git_url":"`+url+`","git_branch":"main","build_cmd":"none","health_path":"/up"}`); !strings.Contains(resp, `"ok":true`) {
		t.Fatalf("deploy: %s", resp)
	}
	got := stored(store)
	t.Logf("EXPECTED: git source stored ACTUAL: %+v", got)
	if got.GitURL != url || got.GitBranch != "main" || got.BuildCmd != "none" || got.HealthPath != "/up" || got.WebhookSecret != secret {
		t.Fatalf("PROBLEM CONFIRMED: after the first deploy the webhook still has no Git source: %+v", got)
	}
}
