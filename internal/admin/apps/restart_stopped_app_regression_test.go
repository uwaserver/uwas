package apps

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// restartReloadDeps reloads the manager from disk like the real server does.
type restartReloadDeps struct{ updInvalidDeps }

func (d *restartReloadDeps) Reload() error {
	_, _, err := d.mgr.LoadAll()
	return err
}

// F73132 (regression): the panel offers Restart on a stopped app. The handler
// cleared the disabled flag on disk only, so the manager still refused the
// start, "is disabled — clear the disabled flag first", on every click.
func TestRestartStartsStoppedApp(t *testing.T) {
	bin := t.TempDir() // LoadAll sweeps containers: keep the real docker out
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	store := apps.NewStore(t.TempDir())
	store.DataRoot = t.TempDir()
	mgr := apps.NewManager(store, nil)
	t.Cleanup(mgr.StopAll)
	if err := mgr.Register(&apps.App{Name: "web", Runtime: apps.RuntimeCustom, Command: "sleep 4894"}); err != nil {
		t.Fatal(err)
	}
	h := New(&restartReloadDeps{updInvalidDeps{mgr: mgr}})
	do := func(fn http.HandlerFunc) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/apps/web/x", nil)
		r.SetPathValue("name", "web")
		rec := httptest.NewRecorder()
		fn(rec, r)
		return rec
	}

	if rec := do(h.Restart); rec.Code != http.StatusOK || !mgr.Get("web").Running {
		t.Fatalf("control: restart of an enabled app: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h.Stop); rec.Code != http.StatusOK || mgr.Get("web").Running {
		t.Fatalf("control: stop: %d %s", rec.Code, rec.Body)
	}
	t.Log("CONTROL OK")
	rec := do(h.Restart)
	t.Logf("EXPECTED: 200, running ACTUAL: %d, running=%v", rec.Code, mgr.Get("web").Running)
	if rec.Code != http.StatusOK || !mgr.Get("web").Running {
		t.Fatalf("PROBLEM CONFIRMED: Restart cannot start a stopped app: %s", rec.Body)
	}
	if def, _ := store.Get("web"); def == nil || def.Disabled {
		t.Fatalf("stored app still disabled: %+v", def)
	}
}
