package apps

import (
	"net/http"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F73380: the edit form shows the default directory as the placeholder of an
// emptied work directory, but the old one was kept behind a 200.
func TestUpdateClearsWorkDir(t *testing.T) {
	d, _ := createGitSetup(t)
	h := New(d)
	old := t.TempDir()
	if err := d.mgr.Register(&apps.App{Name: "wd", Runtime: apps.RuntimeCustom, Command: "sleep 4894", WorkDir: old, Disabled: true}); err != nil {
		t.Fatal(err)
	}
	put := func(body string) string {
		t.Helper()
		if code := updInvalidPut(h, "wd", body); code != http.StatusOK {
			t.Fatalf("%s: status %d", body, code)
		}
		a, err := d.mgr.Store().Get("wd")
		if err != nil || a == nil {
			t.Fatalf("%v %v", a, err)
		}
		return a.WorkDir
	}
	if got := put(`{"description":"x"}`); got != old {
		t.Fatalf("control: an absent work_dir changed it to %q", got)
	}
	t.Log("CONTROL OK")
	want := d.mgr.Store().DefaultWorkDir("wd")
	if got := put(`{"work_dir":""}`); got != want {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED %q ACTUAL %q", want, got)
	}
}
