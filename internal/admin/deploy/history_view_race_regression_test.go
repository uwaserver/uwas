//go:build !windows

package deploy

import (
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F72820: viewing the history of an app not yet cached read the file and then
// cached it without holding the lock throughout, so a deploy recorded in
// between vanished, and the next deploy dropped it from disk too. The history
// file is a FIFO here, so the view blocks inside its read until released.
func TestDeployHistoryViewKeepsConcurrentEntry(t *testing.T) {
	store := apps.NewStore(t.TempDir())
	store.DataRoot = t.TempDir()
	if err := store.Save(&apps.App{Name: "demo", Runtime: apps.RuntimeNode, Command: "true"}); err != nil {
		t.Fatal(err)
	}
	h := New(&branchFilterDeps{mgr: apps.NewManager(store, nil)})
	persistOld := func() {
		if err := persistDeployHistory(store.Dir, "demo", []DeployHistoryEntry{{CommitSHA: "old"}}); err != nil {
			t.Fatal(err)
		}
	}
	persistOld()
	path := deployHistoryPath(store.Dir, "demo")
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	viewed := make(chan struct{})
	go func() {
		defer close(viewed)
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("name", "demo")
		h.DeployHistory(httptest.NewRecorder(), r)
	}()
	fifo, err := os.OpenFile(path, os.O_WRONLY, 0) // returns once the view is reading
	if err != nil {
		t.Fatal(err)
	}
	persistOld() // what the deploy below finds on disk

	recorded := make(chan struct{})
	record := func() {
		defer close(recorded)
		h.recordHistory("demo", DeployHistoryEntry{CommitSHA: "new"})
	}
	if h.deployHistoryMu.TryLock() {
		h.deployHistoryMu.Unlock()
		record() // nothing holds it back: it lands inside the view's read
	} else {
		go record()
	}
	if _, err := fifo.Write(old); err != nil {
		t.Fatal(err)
	}
	fifo.Close()
	<-viewed
	<-recorded

	h.recordHistory("demo", DeployHistoryEntry{CommitSHA: "next"})
	var got []string
	for _, it := range loadDeployHistory(store.Dir, "demo") {
		got = append(got, it.CommitSHA)
	}
	if s := strings.Join(got, " "); s != "next new old" {
		t.Fatalf("persisted history = %q, want %q", s, "next new old")
	}
}
