package deploy

import (
	"fmt"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F72771: the history is persisted to survive a restart, but the first deploy
// after one started from the empty in-memory list and overwrote the file with
// its single entry.
func TestDeployHistorySurvivesRestart(t *testing.T) {
	store := apps.NewStore(t.TempDir())
	store.DataRoot = t.TempDir()
	for _, name := range []string{"demo", "full", "fresh"} {
		if err := store.Save(&apps.App{Name: name, Runtime: apps.RuntimeNode, Command: "true"}); err != nil {
			t.Fatal(err)
		}
	}
	restart := func() *Handler { return New(&branchFilterDeps{mgr: apps.NewManager(store, nil)}) }
	check := func(name string, want ...string) {
		t.Helper()
		items := loadDeployHistory(store.Dir, name)
		got := make([]string, 0, len(items))
		for _, it := range items {
			got = append(got, it.CommitSHA)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s history = %v, want %v", name, got, want)
		}
	}

	h := restart()
	h.recordHistory("demo", DeployHistoryEntry{CommitSHA: "one"})
	h.recordHistory("demo", DeployHistoryEntry{CommitSHA: "two"})
	h = restart()
	h.recordHistory("demo", DeployHistoryEntry{CommitSHA: "three"})
	h.recordHistory("demo", DeployHistoryEntry{CommitSHA: "four"})
	check("demo", "four", "three", "two", "one")

	// The 20-entry bound still holds across a restart.
	for i := 0; i < 20; i++ {
		h.recordHistory("full", DeployHistoryEntry{CommitSHA: fmt.Sprint(i)})
	}
	h = restart()
	h.recordHistory("full", DeployHistoryEntry{CommitSHA: "new"})
	items := loadDeployHistory(store.Dir, "full")
	if len(items) != 20 || items[0].CommitSHA != "new" || items[19].CommitSHA != "1" {
		t.Errorf("full history = %d entries, first %q", len(items), items[0].CommitSHA)
	}

	// No file yet, and a forgotten app must not get its old entries back.
	h.recordHistory("fresh", DeployHistoryEntry{CommitSHA: "a"})
	check("fresh", "a")
	h.ForgetApp(store.Dir, "demo")
	h.recordHistory("demo", DeployHistoryEntry{CommitSHA: "reborn"})
	check("demo", "reborn")
}
