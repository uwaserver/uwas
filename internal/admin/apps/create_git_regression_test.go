package apps

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

type createGitDeps struct {
	updInvalidDeps
	reloads int
}

// ValidateDeployConfig refuses what the admin server's own validator refuses.
func (d *createGitDeps) ValidateDeployConfig(a *apps.App) error {
	if a.Deploy.GitURL != "" && !strings.HasPrefix(a.Deploy.GitURL, "https://") {
		return errors.New("invalid git URL")
	}
	return nil
}

// Reload starts every enabled app that is down, as the server's reload does.
func (d *createGitDeps) Reload() error {
	d.reloads++
	if _, _, err := d.mgr.LoadAll(); err != nil {
		return err
	}
	d.mgr.StartAll()
	return nil
}

func createGitSetup(t *testing.T) (*createGitDeps, func(query, body string) *httptest.ResponseRecorder) {
	t.Helper()
	bin := t.TempDir() // LoadAll sweeps containers: keep the real docker out
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	store := apps.NewStore(t.TempDir())
	store.DataRoot = t.TempDir()
	d := &createGitDeps{updInvalidDeps: updInvalidDeps{mgr: apps.NewManager(store, nil)}}
	t.Cleanup(d.mgr.StopAll)
	h := New(d)
	return d, func(query, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.Create(rec, httptest.NewRequest(http.MethodPost, "/api/v1/apps"+query, strings.NewReader(body)))
		return rec
	}
}

// F73273: git settings were not checked at create, only by the deploy that
// follows. By then the app existed, so correcting a mistyped URL and pressing
// Create again answered "app already exists".
func TestCreateRefusesInvalidGitSettings(t *testing.T) {
	d, create := createGitSetup(t)
	if rec := create("?start=false", `{"name":"good","runtime":"custom","command":"sleep 4894","deploy":{"git_url":"https://example.com/r.git"}}`); rec.Code != http.StatusCreated {
		t.Fatalf("control: %d %s", rec.Code, rec.Body)
	}
	t.Log("CONTROL OK")
	rec := create("?start=false", `{"name":"bad","runtime":"custom","command":"sleep 4894","deploy":{"git_url":"github.com/user/repo"}}`)
	if rec.Code != http.StatusBadRequest || d.mgr.Store().Exists("bad") {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED 400 and no app, ACTUAL %d, stored=%v", rec.Code, d.mgr.Store().Exists("bad"))
	}
}

// F73279: ?start=false creates the app without starting it (the panel's "Git
// source" flow does, before the code is there), but the reload that follows
// started it anyway.
func TestCreateWithStartFalseDoesNotStart(t *testing.T) {
	d, create := createGitSetup(t)
	if rec := create("", `{"name":"now","runtime":"custom","command":"sleep 4894"}`); rec.Code != http.StatusCreated ||
		!d.mgr.Get("now").Running || d.reloads != 1 {
		t.Fatalf("control: %d %s reloads=%d", rec.Code, rec.Body, d.reloads)
	}
	t.Log("CONTROL OK")
	rec := create("?start=false", `{"name":"later","runtime":"custom","command":"sleep 4894"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if d.mgr.Get("later").Running {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED not running after start=false, ACTUAL running")
	}
}

// F73280 / F73281: the edit form's Dockerfile and Port fields, sent empty,
// were ignored behind a 200: the old Dockerfile kept being built and "Empty: a
// free port is picked" never picked one.
func TestUpdateClearsDockerfileAndPort(t *testing.T) {
	d, _ := createGitSetup(t)
	h := New(d)
	if err := d.mgr.Register(&apps.App{Name: "dk", Runtime: apps.RuntimeDocker, WorkDir: t.TempDir(), Port: 18861, Disabled: true,
		Docker: apps.DockerSpec{ContainerPort: 80, Build: apps.DockerBuild{Context: ".", Dockerfile: "old.Dockerfile", Target: "prod"}}}); err != nil {
		t.Fatal(err)
	}
	get := func() *apps.App {
		t.Helper()
		a, err := d.mgr.Store().Get("dk")
		if err != nil || a == nil {
			t.Fatalf("%v %v", a, err)
		}
		return a
	}
	if code := updInvalidPut(h, "dk", `{"docker":{"build":{"context":"src"}}}`); code != http.StatusOK {
		t.Fatalf("control: %d", code)
	}
	if a := get(); a.Docker.Build.Context != "src" || a.Docker.Build.Dockerfile != "old.Dockerfile" || a.Port != 18861 {
		t.Fatalf("control: absent fields changed: %+v", a)
	}
	t.Log("CONTROL OK")
	if code := updInvalidPut(h, "dk", `{"port":0,"docker":{"build":{"context":"src","dockerfile":""}}}`); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	a := get()
	if a.Docker.Build.Dockerfile != "" {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED default Dockerfile, ACTUAL %q", a.Docker.Build.Dockerfile)
	}
	if a.Port == 18861 || a.Port == 0 {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED a newly picked port, ACTUAL %d", a.Port)
	}
	if a.Docker.Build.Target != "prod" || a.Docker.Build.Context != "src" {
		t.Errorf("other build settings changed: %+v", a.Docker.Build)
	}
}
