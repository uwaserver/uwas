//go:build unix

package admin

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/metrics"
)

// F70300 (regression): a deploy registered the app definition it read before
// the git fetch and build. App Delete and Update don't take the deploy lock,
// so deleting the app while its build ran re-created and started it, and an
// edit saved meanwhile was reverted. The build is held on a fifo (no sleeps)
// while the app is deleted or edited.
func TestDeployKeepsDeleteAndEditMadeDuringBuild(t *testing.T) {
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skipf("git-http-backend not found: %v", err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	root := t.TempDir()
	runGit(root, "init", "-q", "--bare", "-b", "main", filepath.Join(root, "repo.git"))
	gitSrv := httptest.NewTLSServer(&cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}})
	defer gitSrv.Close()
	t.Setenv("GIT_SSL_NO_VERIFY", "1")
	src := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(src, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(src, "version.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(src, "add", "-A")
	runGit(src, "commit", "-q", "-m", "initial")
	runGit(src, "push", "-q", filepath.Join(root, "repo.git"), "main")

	// The app "listens" on this server so WaitListening succeeds.
	listener := httptest.NewServer(http.NotFoundHandler())
	defer listener.Close()
	_, p, _ := net.SplitHostPort(strings.TrimPrefix(listener.URL, "http://"))
	port, _ := strconv.Atoi(p)

	type env struct {
		s     *Server
		mgr   *apps.Manager
		store *apps.Store
	}
	// deploy runs one manual deploy; during() runs while the build is blocked.
	deploy := func(during func(e env)) (env, bool) {
		t.Helper()
		gdir := t.TempDir()
		started, gate := filepath.Join(gdir, "started"), filepath.Join(gdir, "gate")
		for _, f := range []string{started, gate} {
			if err := syscall.Mkfifo(f, 0o600); err != nil {
				t.Skipf("mkfifo: %v", err)
			}
		}
		script := filepath.Join(gdir, "build.sh")
		if err := os.WriteFile(script, []byte(fmt.Sprintf("echo x > %s\ncat %s\n", started, gate)), 0o755); err != nil {
			t.Fatal(err)
		}
		store := apps.NewStore(t.TempDir())
		store.DataRoot = t.TempDir()
		if err := store.Save(&apps.App{
			Name: "demo", Runtime: apps.RuntimeCustom, Command: "sleep 999", Port: port,
			WorkDir: filepath.Join(t.TempDir(), "work"),
			Env:     apps.EnvFromMap(map[string]string{"OLD": "1"}),
			Deploy:  apps.DeployConfig{GitURL: gitSrv.URL + "/repo.git", GitBranch: "main", BuildCmd: "sh " + script},
		}); err != nil {
			t.Fatal(err)
		}
		mgr := apps.NewManager(store, logger.New("error", "text"))
		if _, errs, err := mgr.LoadAll(); err != nil || len(errs) > 0 {
			t.Fatalf("load apps: %v %v", err, errs)
		}
		t.Cleanup(mgr.StopAll)
		s := New(&config.Config{Global: config.GlobalConfig{Admin: config.AdminConfig{Listen: "127.0.0.1:0"}}}, logger.New("error", "text"), metrics.New())
		s.mux = &testMux{mux: s.mux.(*http.ServeMux)}
		s.appsMgr = mgr
		e := env{s: s, mgr: mgr, store: store}

		var wg sync.WaitGroup
		rec := httptest.NewRecorder()
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/apps/demo/deploy", strings.NewReader("{}")))
		}()
		if b, err := os.ReadFile(started); err != nil || len(b) == 0 {
			t.Fatalf("build did not start: %v", err)
		}
		if during != nil {
			during(e)
		}
		f, err := os.OpenFile(gate, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		wg.Wait()
		var res struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatalf("deploy response %d: %s", rec.Code, rec.Body.String())
		}
		return e, res.OK
	}
	call := func(e env, method, body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		e.s.mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/apps/demo", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s app: %d %s", method, rec.Code, rec.Body.String())
		}
	}
	running := func(e env) bool {
		inst := e.mgr.Get("demo")
		return inst != nil && inst.Running
	}

	e, ok := deploy(func(e env) { call(e, http.MethodDelete, "") })
	if def, _ := e.store.Get("demo"); def != nil || running(e) || ok {
		t.Errorf("app deleted during build: present=%v running=%v ok=%v, want deleted, stopped, deploy failed", def != nil, running(e), ok)
	}

	e, ok = deploy(func(e env) { call(e, http.MethodPut, `{"env":{"OLD":"1","NEW":"2"}}`) })
	var envNow map[string]string
	if def, _ := e.store.Get("demo"); def != nil {
		envNow = def.Env.Map()
	}
	if envNow["NEW"] != "2" || !ok || !running(e) {
		t.Errorf("env edited during build: env=%v ok=%v running=%v, want edit kept and app running", envNow, ok, running(e))
	}

	e, ok = deploy(nil)
	if def, _ := e.store.Get("demo"); def == nil || !ok || !running(e) {
		t.Errorf("control: plain deploy ok=%v running=%v present=%v", ok, running(e), def != nil)
	}
}
