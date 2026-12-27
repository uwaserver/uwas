package selfupdate

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestRestartAfterUpdateHelper runs inside a copy of this test binary (see
// TestRestartAfterUpdateExecsInstalledBinary): it updates that copy N times
// and reports the path RestartSelf's re-exec fallback would exec.
func TestRestartAfterUpdateHelper(t *testing.T) {
	updates := os.Getenv("UWAS_SELFUPDATE_RESTART_HELPER")
	if updates == "" {
		t.Skip("helper process only")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/SHA256SUMS") {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "NEWBINARY")
	}))
	defer srv.Close()
	isTrustedDownloadURL = func(string) bool { return true }
	runtimeGOOS = "linux"
	systemctlRestartFn = func() ([]byte, error) { return nil, errors.New("no systemd") }
	var execPath string
	syscallExecFn = func(argv0 string, argv, env []string) error { execPath = argv0; return nil }
	n, _ := strconv.Atoi(updates)
	for i := 0; i < n; i++ {
		if err := Update(srv.URL + "/dl/uwas-linux-amd64"); err != nil {
			t.Fatalf("update %d: %v", i+1, err)
		}
	}
	if err := RestartSelf(nil); err != nil {
		t.Fatalf("RestartSelf: %v", err)
	}
	t.Logf("EXEC_PATH=%s", execPath)
}

// Update moves the running binary to <exe>.bak and deletes it, so on Linux
// os.Executable then names the deleted backup. RestartSelf must still exec
// the new binary at <exe>, and a second Update in the same process must still
// find it (F70700). Runs a copy of the test binary so only the copy is replaced.
func TestRestartAfterUpdateExecsInstalledBinary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("relies on /proc/self/exe naming a renamed, deleted binary")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	for _, updates := range []int{0, 1, 2} {
		t.Run(strconv.Itoa(updates)+"_updates", func(t *testing.T) {
			exe := filepath.Join(t.TempDir(), "uwas")
			if err := os.WriteFile(exe, data, 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, "-test.run=^TestRestartAfterUpdateHelper$", "-test.v", "-test.count=1")
			cmd.Env = append(os.Environ(), "UWAS_SELFUPDATE_RESTART_HELPER="+strconv.Itoa(updates))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("helper failed: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "EXEC_PATH="+exe+"\n") {
				t.Fatalf("re-exec path: want %s\n%s", exe, out)
			}
			if updates > 0 {
				if b, _ := os.ReadFile(exe); string(b) != "NEWBINARY" {
					t.Fatalf("new binary not installed at %s", exe)
				}
			}
		})
	}
}

// A failed install whose restore also fails leaves no binary at <exe>; the
// error must say so and name the backup (F70701).
func TestUpdateReportsFailedRestore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/SHA256SUMS") {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "NEW")
	}))
	defer srv.Close()
	exe := filepath.Join(t.TempDir(), "uwas")
	if err := os.WriteFile(exe, []byte("OLD"), 0o755); err != nil {
		t.Fatal(err)
	}
	oTrust, oExe, oEval, oRename := isTrustedDownloadURL, osExecutableFn, evalSymlinksFn, osRenameFn
	t.Cleanup(func() {
		isTrustedDownloadURL, osExecutableFn, evalSymlinksFn, osRenameFn = oTrust, oExe, oEval, oRename
	})
	isTrustedDownloadURL = func(string) bool { return true }
	osExecutableFn = func() (string, error) { return exe, nil }
	evalSymlinksFn = func(p string) (string, error) { return p, nil }
	osRenameFn = func(from, to string) error {
		if to == exe {
			if from == exe+".bak" {
				return errors.New("restore failed")
			}
			return errors.New("install failed")
		}
		return os.Rename(from, to)
	}
	err := Update(srv.URL + "/dl/uwas-linux-amd64")
	if err == nil || !strings.Contains(err.Error(), "install failed") ||
		!strings.Contains(err.Error(), "restore failed") || !strings.Contains(err.Error(), exe+".bak") {
		t.Fatalf("error must report the failed restore and the backup path, got: %v", err)
	}
	if b, _ := os.ReadFile(exe + ".bak"); string(b) != "OLD" {
		t.Fatalf("old binary not left at %s.bak", exe)
	}
}
