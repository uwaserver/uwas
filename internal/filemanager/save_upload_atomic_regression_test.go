package filemanager

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type uploadLimitReader struct {
	data  []byte
	sent  bool
	onEOF func()
}

func (r *uploadLimitReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, r.data), nil
	}
	if r.onEOF != nil {
		r.onEOF()
		r.onEOF = nil
	}
	return 0, io.EOF
}

// F72715: SaveUpload replacing an existing regular file must commit atomically
// via Rename rather than truncating the destination in place for a second copy.
func TestSaveUploadReplacesExistingFileAtomically(t *testing.T) {
	// In a process of its own: the limit is process-wide, and the go tool's test
	// log failed the package when it was flushed while the limit was low.
	if os.Getenv("UWAS_TEST_FSIZE_CHILD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSaveUploadReplacesExistingFileAtomically$", "-test.v")
		cmd.Env = append(os.Environ(), "UWAS_TEST_FSIZE_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestSaveUploadReplacesExistingFileAtomically") {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "important.txt")
	if err := os.WriteFile(target, []byte("ORIGINAL_CONTENT"), 0o640); err != nil {
		t.Fatal(err)
	}

	var origLim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &origLim); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &origLim) })

	payload := bytes.Repeat([]byte("A"), 4096)
	src := &uploadLimitReader{
		data: payload,
		onEOF: func() {
			low := syscall.Rlimit{Cur: 512, Max: origLim.Max}
			_ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &low)
		},
	}
	n, err := SaveUpload(dir, "important.txt", src)
	_ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &origLim)
	if err != nil {
		t.Fatalf("SaveUpload failed: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("SaveUpload returned n=%d, want %d", n, len(payload))
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("target content mismatch: len=%d", len(got))
	}
	fi, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %#o, want 0640", fi.Mode().Perm())
	}
}
