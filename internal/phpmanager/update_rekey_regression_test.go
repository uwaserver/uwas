//go:build unix

package phpmanager

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// updatablePHP is a manager whose single php-cgi reports *version; workers it
// starts are sleeping processes.
func updatablePHP(t *testing.T, version *string) *Manager {
	t.Helper()
	dir := t.TempDir()
	bin, ini := filepath.Join(dir, "php-cgi"), filepath.Join(dir, "php.ini")
	for _, p := range []string{bin, ini} {
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	origPaths := candidatePathsFunc
	candidatePathsFunc = func() []string { return []string{bin} }
	m := New(logger.New("error", "text"))
	m.execCommand = func(_ string, args ...string) *exec.Cmd {
		switch args[0] {
		case "-v":
			return exec.Command("echo", "PHP "+*version+" (cgi-fcgi)")
		case "-i":
			return exec.Command("echo", "Loaded Configuration File => "+ini)
		case "-m":
			return exec.Command("echo", "[PHP Modules]")
		}
		return exec.Command("sleep", "60")
	}
	t.Cleanup(func() { m.StopAll(); candidatePathsFunc = origPaths })
	if err := m.Detect(); err != nil {
		t.Fatal(err)
	}
	return m
}

func sharedPID(m *Manager) int {
	for _, st := range m.Status() {
		if st.Running {
			return st.PID
		}
	}
	return 0
}

func waitGone(t *testing.T, m *Manager, pid int) bool {
	t.Helper()
	for i := 0; i < 200; i++ {
		if !m.isProcessRunning(pid) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// F73122: the process table is keyed by the full version. After a patch update
// (8.4.19 -> 8.4.20) and the re-detection that follows it, the running worker
// could no longer be found: the panel showed it stopped, Stop and Restart
// answered "not running", and it kept its port until UWAS itself stopped.
func TestSharedWorkerIsStillManagedAfterPatchUpdate(t *testing.T) {
	version := "8.4.19"
	m := updatablePHP(t, &version)
	if err := m.StartFPM("8.4", "127.0.0.1:19801"); err != nil {
		t.Fatal(err)
	}
	pid := sharedPID(m)
	if err := m.Detect(); err != nil || pid == 0 || sharedPID(m) != pid {
		t.Fatalf("control: pid %d, after a rescan %d, err %v", pid, sharedPID(m), err)
	}
	t.Log("CONTROL OK: a rescan without an update keeps the worker listed")

	version = "8.4.20"
	if err := m.Detect(); err != nil {
		t.Fatal(err)
	}
	if got := sharedPID(m); got != pid {
		t.Errorf("EXPECTED: worker %d listed as running\nACTUAL: %d\nPROBLEM CONFIRMED", pid, got)
	}
	if err := m.StartFPM("8.4", "127.0.0.1:19801"); err == nil {
		t.Error("a second worker was started beside the running one")
	}
	if err := m.RestartFPM("8.4"); err != nil {
		t.Errorf("EXPECTED: restarted\nACTUAL: %v\nPROBLEM CONFIRMED", err)
	}
	if !waitGone(t, m, pid) {
		t.Error("the old worker survived the restart")
	}
	pid = sharedPID(m)
	version = "8.4.21"
	_ = m.Detect()
	if err := m.StopFPM("8.4"); err != nil || !waitGone(t, m, pid) {
		t.Errorf("EXPECTED: stopped\nACTUAL: %v\nPROBLEM CONFIRMED", err)
	}
	if !t.Failed() {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}

// A worker that dies on its own after it was moved to the new version must
// leave the table, or the next start would be refused as "already running".
func TestMovedWorkerThatExitsLeavesTheTable(t *testing.T) {
	version := "8.4.19"
	m := updatablePHP(t, &version)
	if err := m.StartFPM("8.4", "127.0.0.1:19802"); err != nil {
		t.Fatal(err)
	}
	version = "8.4.20"
	_ = m.Detect()
	m.processes.Range(func(_, v any) bool { _ = killProcessGroup(v.(*processInfo).cmd); return true })
	deadline := time.Now().Add(5 * time.Second)
	for {
		left := 0
		m.processes.Range(func(_, _ any) bool { left++; return true })
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("dead worker still in the process table")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := m.StartFPM("8.4", "127.0.0.1:19802"); err != nil {
		t.Fatalf("start after exit: %v", err)
	}
}

// F73124: a plan that is only comments installs nothing; RunInstall reported
// success for it, so the panel and the CLI said PHP was installed.
func TestRunInstallFailsWhenNothingCanBeInstalled(t *testing.T) {
	origGOOS, origRead, origExec := runtimeGOOSInstall, readOSRelease, installExecCommand
	t.Cleanup(func() { runtimeGOOSInstall, readOSRelease, installExecCommand = origGOOS, origRead, origExec })
	runtimeGOOSInstall = "linux"
	installExecCommand = func(string, ...string) *exec.Cmd { return exec.Command("true") }
	id := "fedora"
	readOSRelease = func() ([]byte, error) { return []byte("ID=\"" + id + "\"\nVERSION_ID=\"9.6\"\n"), nil }
	if _, err := RunInstall("8.4"); err != nil {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK: a supported distribution installs")
	id = "gentoo"
	out, err := RunInstall("8.4")
	if err == nil {
		t.Fatalf("EXPECTED: an error, nothing was installed\nACTUAL: success, output %q\nPROBLEM CONFIRMED", out)
	}
	if !strings.Contains(out, "# Install php8.4-cgi") {
		t.Errorf("the instructions are missing from the output: %q", out)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73125: AlmaLinux identifies itself as ID="almalinux"; only "alma" was known,
// so install, update and uninstall had no plan there.
func TestAlmaLinuxUsesTheRHELPlans(t *testing.T) {
	origGOOS, origRead := runtimeGOOSInstall, readOSRelease
	t.Cleanup(func() { runtimeGOOSInstall, readOSRelease = origGOOS, origRead })
	runtimeGOOSInstall = "linux"
	id := "rocky"
	readOSRelease = func() ([]byte, error) { return []byte("ID=\"" + id + "\"\nVERSION_ID=\"9.6\"\n"), nil }
	plans := func() string {
		var all []string
		for _, i := range []InstallInfo{GetInstallInfo("8.4"), GetUpdateInfo("8.4"), GetUninstallInfo("8.4", false)} {
			all = append(all, strings.Join(i.Commands, "\n"))
		}
		return strings.Join(all, "\n--\n")
	}
	want := plans()
	if !strings.Contains(want, "dnf upgrade -y php84-php*") || !strings.Contains(want, "remi-release-9.rpm") {
		t.Fatalf("control: %s", want)
	}
	t.Log("CONTROL OK: Rocky Linux has dnf plans")
	id = "almalinux"
	if got := plans(); got != want {
		t.Fatalf("EXPECTED: the Rocky Linux plans\nACTUAL: %s\nPROBLEM CONFIRMED", got)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
