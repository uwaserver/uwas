package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

func buildTestTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Typeflag: tar.TypeReg,
		Mode:     0o644,
		Size:     int64(len(content)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// F72711: RestoreBackup must accept archives at the exact inclusive MaxTotalSize
// and reject oversized entries before publishing them over existing files.
func TestRestoreBackupMaxTotalSizeBoundaryAndNoPrematurePublish(t *testing.T) {
	dir := t.TempDir()
	backupDir := filepath.Join(dir, "backups")
	cfgDir := filepath.Join(dir, "cfg")
	os.MkdirAll(backupDir, 0o755)
	os.MkdirAll(cfgDir, 0o755)

	mgr := New(config.BackupConfig{
		Enabled:      true,
		MaxFileSize:  1024 * 1024,
		MaxTotalSize: 1024,
		Local:        config.BackupLocalConfig{Path: backupDir},
	}, logger.New("error", "text"))
	mgr.SetPaths(cfgDir, filepath.Join(dir, "certs"))

	// Exact limit (1024 bytes) must succeed.
	if err := os.WriteFile(filepath.Join(backupDir, "exact.tar.gz"), buildTestTarGz(t, "config/uwas.yaml", bytes.Repeat([]byte("a"), 1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.RestoreBackup("exact.tar.gz", "local"); err != nil {
		t.Fatalf("exact MaxTotalSize rejected: %v", err)
	}

	// Oversized entry (2048 > 1024) must fail without overwriting existing file.
	if err := os.WriteFile(filepath.Join(cfgDir, "uwas.yaml"), []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "over.tar.gz"), buildTestTarGz(t, "config/uwas.yaml", bytes.Repeat([]byte("X"), 2048)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.RestoreBackup("over.tar.gz", "local"); err == nil {
		t.Fatal("oversized archive accepted")
	}
	if got, _ := os.ReadFile(filepath.Join(cfgDir, "uwas.yaml")); string(got) != "ORIGINAL" {
		t.Fatalf("existing file overwritten before MaxTotalSize check: len=%d", len(got))
	}
}

// F72712: safeBackupFilename must reject "." and S3Provider.Upload must validate filename.
func TestS3ProviderRejectsDotAndTraversalFilenames(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	p := NewS3Provider(ts.URL, "mybucket", "us-east-1", "ak", "sk")
	for _, bad := range []string{".", "..", "../other/evil.tar.gz", "sub/a.tar.gz"} {
		if err := p.Upload(context.Background(), bad, bytes.NewReader([]byte("x"))); err == nil {
			t.Errorf("Upload(%q) succeeded, want error", bad)
		}
		if err := p.Delete(context.Background(), bad); err == nil {
			t.Errorf("Delete(%q) succeeded, want error", bad)
		}
		if rc, err := p.Download(context.Background(), bad); err == nil {
			rc.Close()
			t.Errorf("Download(%q) succeeded, want error", bad)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("HTTP server received %d requests for invalid filenames", hits.Load())
	}
}
