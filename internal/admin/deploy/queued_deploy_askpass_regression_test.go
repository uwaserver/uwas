package deploy

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73700: a GIT_ASKPASS in UWAS's own environment (an editor's terminal sets
// one) left two entries, and git got the no-op helper instead of the token.
func TestGitTokenWinsOverInheritedAskpass(t *testing.T) {
	password := func() string {
		env, _, cleanup, err := gitAuthEnv("https://git.test/a/b.git", "", "tok3n")
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		cmd := exec.Command("sh", "-c", `"$GIT_ASKPASS" Password`) // as git does
		cmd.Env = env
		out, _ := cmd.Output()
		return strings.TrimSpace(string(out))
	}
	t.Setenv("GIT_ASKPASS", "x")
	os.Unsetenv("GIT_ASKPASS")
	if got := password(); got != "tok3n" {
		t.Fatalf("control: git is given %q", got)
	}
	t.Setenv("GIT_ASKPASS", "/usr/share/code/askpass.sh")
	if got := password(); got != "tok3n" {
		t.Errorf("git is given %q instead of the token", got)
	}
}

// queuedDeployDeps reports each registry lookup, so that a test can change the
// app after a request has read it and before it gets the deploy lock.
type queuedDeployDeps struct {
	*countDeps
	validated chan struct{}
}

func (d *queuedDeployDeps) ValidateDeployConfig(*apps.App) error {
	select {
	case d.validated <- struct{}{}:
	default:
	}
	return nil
}

// F73701: a manual deploy that waited for another one ran with the settings read
// before the wait: an app deleted meanwhile was fetched and built again, and
// saved Git settings were ignored. The webhook path reads the app under the lock.
func TestQueuedDeployUsesTheAppAsStoredNow(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	run := func(meanwhile func(*apps.Store, *apps.App)) (int, string, *apps.App) {
		serveURL, _ := newServedRepo(t, "v1")
		store := apps.NewStore(t.TempDir())
		store.DataRoot = t.TempDir()
		app := &apps.App{Name: "demo", Runtime: apps.RuntimeNode, Command: "true",
			Deploy: apps.DeployConfig{GitURL: serveURL, GitBranch: "main", BuildCmd: "touch built-old"}}
		if err := store.Save(app); err != nil {
			t.Fatal(err)
		}
		app, _ = store.Get("demo")
		d := &queuedDeployDeps{&countDeps{branchFilterDeps: &branchFilterDeps{mgr: apps.NewManager(store, nil)}}, make(chan struct{}, 1)}
		h := New(d)
		lock := h.getDeployLock("demo")
		lock.Lock() // a deploy of the same app is in flight
		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
			r.SetPathValue("name", "demo")
			h.Deploy(rec, r)
		}()
		<-d.validated
		meanwhile(store, app)
		lock.Unlock()
		<-done
		return rec.Code, rec.Body.String(), app
	}
	built := func(app *apps.App, name string) bool {
		_, err := os.Stat(app.WorkDir + "/" + name)
		return err == nil
	}

	if code, body, app := run(func(*apps.Store, *apps.App) {}); code != 200 || !strings.Contains(body, `"ok":true`) || !built(app, "built-old") {
		t.Fatalf("control: %d %s", code, body)
	}
	code, body, app := run(func(s *apps.Store, _ *apps.App) {
		if err := s.Delete("demo"); err != nil {
			t.Error(err)
		}
	})
	if code != http.StatusNotFound || built(app, "built-old") {
		t.Errorf("deleted app: %d %s, built: %v", code, body, built(app, "built-old"))
	}
	code, body, app = run(func(s *apps.Store, a *apps.App) {
		edited := *a
		edited.Deploy.BuildCmd = "touch built-new"
		if err := s.Save(&edited); err != nil {
			t.Error(err)
		}
	})
	if code != 200 || built(app, "built-old") || !built(app, "built-new") {
		t.Errorf("edited app: %d %s, old build %v, new build %v", code, body, built(app, "built-old"), built(app, "built-new"))
	}
}
