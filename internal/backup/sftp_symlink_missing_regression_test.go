//go:build unix

package backup

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F72919: with remote_path a symlink (a backup volume linked into place),
// uploads went through the link but find, which does not follow a link given as
// its start point, listed nothing: the panel showed no backups and retention
// never deleted one.
func TestSFTPListFollowsSymlinkedRemotePath(t *testing.T) {
	host, port := startShellSSHServer(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := NewSFTPProvider(host, port, "u", "", "p", filepath.Join(dir, "link"), true).
		Upload(ctx, "uwas-backup-1.tar.gz", strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"real", "real/", "link", "link/"} {
		infos, err := NewSFTPProvider(host, port, "u", "", "p", dir+"/"+name, true).List(ctx)
		if err != nil || len(infos) != 1 || infos[0].Name != "uwas-backup-1.tar.gz" || infos[0].Size != 4 {
			t.Errorf("remote_path %s: List = %+v, %v; want the uploaded archive", name, infos, err)
		}
	}
}

// F72920: a remote archive that does not exist was opened as an empty one
// (SFTP, 200 with no bytes) or reported as a server fault (S3), and a remote
// read that failed looked like the end of the file.
func TestRemoteDownloadReportsMissingAndFailedReads(t *testing.T) {
	host, port := startShellSSHServer(t)
	dir := t.TempDir()
	for name, body := range map[string]string{"ok.tar.gz": "data", "empty.tar.gz": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.tar.gz"), 0o755); err != nil {
		t.Fatal(err)
	}
	s3 := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(s3.Close)
	m := New(config.BackupConfig{Local: config.BackupLocalConfig{Path: t.TempDir()}}, logger.New("error", "text"))
	m.SetPaths(filepath.Join(t.TempDir(), "uwas.yaml"), "")
	m.providers["sftp"] = NewSFTPProvider(host, port, "u", "", "p", dir, true)
	m.providers["s3"] = NewS3Provider(s3.URL, "b", "k", "s", "")
	ctx := context.Background()

	for name, want := range map[string]string{"ok.tar.gz": "data", "empty.tar.gz": ""} {
		rc, err := m.OpenBackup(ctx, name, "sftp")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := io.ReadAll(rc)
		rc.Close()
		if err != nil || string(got) != want {
			t.Errorf("%s: read %q, %v; want %q", name, got, err, want)
		}
	}
	for _, prov := range []string{"local", "sftp", "s3"} {
		if rc, err := m.OpenBackup(ctx, "missing.tar.gz", prov); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: OpenBackup of a missing archive: err = %v, want ErrNotFound", prov, err)
			if rc != nil {
				rc.Close()
			}
		}
		if err := m.RestoreBackup("missing.tar.gz", prov); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: RestoreBackup of a missing archive: err = %v, want ErrNotFound", prov, err)
		}
	}
	// There, but unreadable: a failure, not a missing archive.
	if _, err := m.OpenBackup(ctx, "dir.tar.gz", "sftp"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("unreadable archive: err = %v, want a failure other than ErrNotFound", err)
	}
}

// F72920, a read that fails after some data: startListSSHServer writes out and
// ends with the given status, or drops the channel without one.
func TestSFTPDownloadFailureAfterDataIsNotEOF(t *testing.T) {
	for exit, wantErr := range map[int]bool{0: false, 1: true, -1: true} {
		host, port := startListSSHServer(t, exit, "partial")
		// The stub answers commands containing "find ".
		rc, err := NewSFTPProvider(host, port, "u", "", "p", "/find /b", true).Download(context.Background(), "a.tar.gz")
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(rc)
		rc.Close()
		if string(got) != "partial" || (err != nil) != wantErr {
			t.Errorf("exit %d: read %q, err = %v; want error %v", exit, got, err, wantErr)
		}
	}
}
