//go:build !windows

package deploy

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F72840: deleting an app cleared its cached history and removed the file in
// separate steps, and a finishing deploy checked for the deletion before taking
// the lock. A history view or a deploy in between brought the entries back, and
// an app re-created under the name inherited them.
func TestForgetAppLeavesNoHistoryBehind(t *testing.T) {
	if n := forgetDuringView(t); n != 0 {
		t.Errorf("history viewed during the delete: %d entries left", n)
	}
	if n := forgetDuringRecord(t); n != 0 {
		t.Errorf("deploy finished during the delete: %d entries left", n)
	}
}

func newForgetFixture(t *testing.T) (*Handler, *apps.Store) {
	store := apps.NewStore(t.TempDir())
	store.DataRoot = t.TempDir()
	if err := store.Save(&apps.App{Name: "demo", Runtime: apps.RuntimeNode, Command: "true"}); err != nil {
		t.Fatal(err)
	}
	h := New(&branchFilterDeps{mgr: apps.NewManager(store, nil)})
	h.recordHistory("demo", DeployHistoryEntry{CommitSHA: "old"})
	return h, store
}

func viewDemoHistory(h *Handler) {
	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("name", "demo")
	h.DeployHistory(httptest.NewRecorder(), r)
}

// what an app re-created under the name starts with
func entriesLeft(h *Handler, store *apps.Store) int {
	h.deployHistoryMu.Lock()
	defer h.deployHistoryMu.Unlock()
	return len(h.deployHistory["demo"]) + len(loadDeployHistory(store.Dir, "demo"))
}

func forgetDuringView(t *testing.T) int {
	h, store := newForgetFixture(t)
	h.lastWebhookMu.Lock() // holds ForgetApp right after it cleared the memory
	done := make(chan struct{})
	go func() { defer close(done); h.ForgetApp(store.Dir, "demo") }()
	for {
		h.deployHistoryMu.Lock()
		_, cached := h.deployHistory["demo"]
		h.deployHistoryMu.Unlock()
		if !cached {
			break
		}
	}
	viewDemoHistory(h)
	h.lastWebhookMu.Unlock()
	<-done
	return entriesLeft(h, store)
}

func forgetDuringRecord(t *testing.T) int {
	h, store := newForgetFixture(t)
	app := filepath.Join(store.Dir, "demo.yaml")
	def, err := os.ReadFile(app)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(app); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(app, 0o600); err != nil {
		t.Fatal(err)
	}
	recorded := make(chan struct{})
	go func() { defer close(recorded); h.recordHistory("demo", DeployHistoryEntry{CommitSHA: "late"}) }()
	fifo, err := os.OpenFile(app, os.O_WRONLY, 0) // returns once the deleted check reads the app
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(app) // the app is deleted now
	forgot := make(chan struct{})
	forget := func() { defer close(forgot); h.ForgetApp(store.Dir, "demo") }
	if h.deployHistoryMu.TryLock() {
		h.deployHistoryMu.Unlock()
		forget()
	} else {
		go forget()
	}
	if _, err := fifo.Write(def); err != nil {
		t.Fatal(err)
	}
	fifo.Close()
	<-recorded
	<-forgot
	return entriesLeft(h, store)
}
