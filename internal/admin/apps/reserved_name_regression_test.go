package apps

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73805: an app's files are in <data>/<name>, next to <data>/logs and
// <data>/run, where the logs and port files of every app are.
func TestCreateRefusesReservedName(t *testing.T) {
	d, post := createGitSetup(t)
	create := func(name string) *httptest.ResponseRecorder {
		return post("?start=false", `{"name":"`+name+`","runtime":"custom","command":"sleep 4894"}`)
	}
	for _, name := range []string{"logs", "run", " Logs "} {
		if rec := create(name); rec.Code != 400 || !strings.Contains(rec.Body.String(), "reserved") {
			t.Errorf("%q: %d %s", name, rec.Code, rec.Body)
		}
	}
	if d.mgr.Store().Exists("logs") {
		t.Error("the refused app was stored")
	}
	if rec := create("logs-viewer"); rec.Code >= 300 {
		t.Errorf("control: %d %s", rec.Code, rec.Body)
	}
	// One created before the rule stays manageable.
	if err := os.WriteFile(filepath.Join(d.mgr.Store().Dir, "logs.yaml"), []byte("name: logs\nruntime: custom\ncommand: sleep 4894\ndisabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, skipped, err := d.mgr.LoadAll()
	if err != nil || len(skipped) != 0 || len(loaded) != 2 {
		t.Errorf("existing app: %d loaded, skipped %v, %v", len(loaded), skipped, err)
	}
	if a, err := d.mgr.Store().Get("logs"); err != nil || a == nil || a.Validate() != nil || d.mgr.Get("logs") == nil {
		t.Errorf("existing app: %v %v", a, err)
	}
}
