//go:build linux

package apps

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// F73272: an app is started through a shell, and npm, gunicorn or puma do the
// real work in child processes. Stats read only the first process, so an app
// using hundreds of MB was shown with the few MB of its launcher.
func TestStatsCountTheAppsChildProcesses(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	const want = 60 << 20
	dir := t.TempDir()
	work := filepath.Join(dir, "w")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"hold.py":   "import time\nx = bytearray(b'x' * (64 << 20))\ntime.sleep(60)\n",
		"launch.py": "import subprocess, sys\nsubprocess.call([sys.executable, 'hold.py'])\n",
	} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mgr := NewManager(NewStore(filepath.Join(dir, "apps.d")), logger.New("error", "text"))
	t.Cleanup(mgr.StopAll)
	stats := func(name, script string) *Stats {
		t.Helper()
		if err := mgr.Register(&App{Name: name, Runtime: RuntimeCustom, Command: "exec " + py + " " + script, WorkDir: work}); err != nil {
			t.Fatal(err)
		}
		if err := mgr.Start(name); err != nil {
			t.Fatal(err)
		}
		s := mgr.Stats(name)
		for deadline := time.Now().Add(5 * time.Second); s.MemoryRSS < want && time.Now().Before(deadline); s = mgr.Stats(name) {
			time.Sleep(50 * time.Millisecond)
		}
		return s
	}
	if s := stats("single", "hold.py"); s.MemoryRSS < want || s.MemoryRSS > 2*want {
		t.Fatalf("control: RSS of a single process = %d, want about %d", s.MemoryRSS, 64<<20)
	}
	t.Log("CONTROL OK")
	if s := stats("launcher", "launch.py"); s.MemoryRSS < want {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED RSS >= %d held by the app's child, ACTUAL %d", want, s.MemoryRSS)
	} else if s.MemoryRSS > 2*want {
		t.Errorf("RSS %d counts processes of another app", s.MemoryRSS)
	}
}
