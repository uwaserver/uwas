package filemanager

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type hookAtEOF struct {
	io.Reader
	hook func()
}

func (h hookAtEOF) Read(p []byte) (int, error) {
	n, err := h.Reader.Read(p)
	if err == io.EOF {
		h.hook()
	}
	return n, err
}

// F72953: a write or upload that created a new file and then failed (disk full)
// reported an error but left the truncated file in the site.
func TestFailedNewFileIsRemoved(t *testing.T) {
	// In a process of its own: "go test" writes its log of opened files in this
	// one, and failed when a part of it fell into the size limit.
	if os.Getenv("UWAS_TEST_FSIZE_CHILD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestFailedNewFileIsRemoved$", "-test.count=1", "-test.v")
		cmd.Env = append(os.Environ(), "UWAS_TEST_FSIZE_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestFailedNewFileIsRemoved") {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	limit := func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 4096, Max: old.Max}) }
	restore := func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old) }
	defer restore()

	body := strings.Repeat("x", 20000)
	for name, write := range map[string]func(base string) error{
		"write": func(base string) error { limit(); return WriteFile(base, "new.txt", []byte(body)) },
		"upload": func(base string) error {
			_, err := SaveUpload(base, "new.txt", hookAtEOF{strings.NewReader(body), limit})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			if err := os.WriteFile(filepath.Join(base, "other.txt"), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			err := write(base)
			restore()
			if err == nil {
				t.Fatal("the write past the size limit reported success")
			}
			entries, _ := os.ReadDir(base)
			if len(entries) != 1 || entries[0].Name() != "other.txt" {
				t.Fatalf("left behind after a failed write: %v", entries)
			}
			if err := WriteFile(base, "new.txt", []byte(body)); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(filepath.Join(base, "new.txt")); string(b) != body {
				t.Fatalf("retry wrote %d bytes", len(b))
			}
		})
	}
}
