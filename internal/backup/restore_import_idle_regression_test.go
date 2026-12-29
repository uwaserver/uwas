package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// ctxProvider serves one archive whose reads fail once the download context
// ends, as an S3 body or SSH stream does. With stallAt > 0 the stream hangs
// after that many bytes until the context ends.
type ctxProvider struct {
	funcProvider
	data    []byte
	stallAt int
	ctx     context.Context
}

func (p *ctxProvider) Download(ctx context.Context, _ string) (io.ReadCloser, error) {
	p.ctx = ctx
	return io.NopCloser(&ctxReader{ctx: ctx, r: bytes.NewReader(p.data), left: p.stallAt, stalls: p.stallAt > 0}), nil
}

type ctxReader struct {
	ctx    context.Context
	r      io.Reader
	left   int
	stalls bool
}

func (c *ctxReader) Read(b []byte) (int, error) {
	if c.stalls && c.left == 0 {
		select {
		case <-c.ctx.Done():
		case <-time.After(20 * time.Second):
			return 0, io.ErrUnexpectedEOF
		}
	}
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	if c.stalls && len(b) > c.left {
		b = b[:c.left]
	}
	n, err := c.r.Read(b)
	c.left -= n
	return n, err
}

// F72924: nothing is read from the archive while its dump is imported, so an
// import longer than the idle timeout cancelled the download and the restore
// failed with everything after the dump unread.
func TestRestoreOutlivesIdleTimeoutDuringImport(t *testing.T) {
	withIdleTimeout(t, 300*time.Millisecond)
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := writeRandomEntry(tw, "databases/native-all-databases.sql", 1024); err != nil {
		t.Fatal(err)
	}
	if err := writeRandomEntry(tw, "databases/docker-app.sql", 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}

	p := &ctxProvider{data: buf.Bytes()}
	orig := importDatabaseDumpFunc
	t.Cleanup(func() { importDatabaseDumpFunc = orig })
	var importTime time.Duration
	importDatabaseDumpFunc = testImportHook(func([]byte, *logger.Logger) error {
		select { // the client works until the download is cut off, or finishes
		case <-p.ctx.Done():
		case <-time.After(importTime):
		}
		return nil
	})
	m, _ := testManager(t)
	m.providers["ctx"] = p
	cfg := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(cfg, []byte("global: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.SetPaths(cfg, "")

	if err := m.RestoreBackup("a.tar.gz", "ctx"); err != nil {
		t.Fatalf("control, quick import: %v", err)
	}
	importTime = 4 * opIdleTimeout
	if err := m.RestoreBackup("a.tar.gz", "ctx"); err != nil {
		t.Errorf("restore with a long import: %v", err)
	}
	// The countdown is on again after the import: a stalled stream is dropped.
	p.stallAt = 256 << 10
	start := time.Now()
	if err := m.RestoreBackup("a.tar.gz", "ctx"); err == nil || time.Since(start) > 15*time.Second {
		t.Errorf("stream stalled after the import: err = %v after %v, want it abandoned", err, time.Since(start))
	}
}
