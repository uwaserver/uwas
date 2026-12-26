package filemanager

import (
	"io"
	"os"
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
