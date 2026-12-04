//go:build linux

package filemanager

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestWriteFileFailureChild runs WriteFile under RLIMIT_FSIZE in a child
// process: a write past the limit fails (EFBIG) the way one does on a full
// disk.
func TestWriteFileFailureChild(t *testing.T) {
	base := os.Getenv("UWAS_FM_FSIZE_BASE")
	if base == "" {
		t.Skip("helper for TestWriteFileFailureKeepsOldContent")
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 64, Max: 64}); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(base, "wp-config.php", []byte(strings.Repeat("NEW-LINE-OF-CONFIG;", 10))); err == nil {
		t.Fatal("write past RLIMIT_FSIZE succeeded")
	}
	os.Stdout.WriteString("CHILD-WROTE\n")
}

// F71101: WriteFile truncated the existing file before writing, so a write
// that failed part-way (disk full) left a prefix of the new content and the old
// content was gone.
func TestWriteFileFailureKeepsOldContent(t *testing.T) {
	base := t.TempDir()
	const old = "ORIGINAL-CONFIG define('DB_NAME','site');\n"
	path := filepath.Join(base, "wp-config.php")
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWriteFileFailureChild$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), "UWAS_FM_FSIZE_BASE="+base)
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("CHILD-WROTE")) {
		t.Fatalf("helper failed: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(path); string(got) != old {
		t.Fatalf("failed write destroyed the file: %q", got)
	}
	entries, _ := os.ReadDir(base)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".upload-") {
			t.Errorf("staged file %s left behind", e.Name())
		}
	}
}
