//go:build unix

package backup

import (
	"archive/tar"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// gapsHandler returns a handler whose PATH holds only the given programs.
func gapsHandler(t *testing.T, cfg config.BackupConfig, programs map[string]string) (*Handler, *backup.BackupManager, string) {
	t.Helper()
	bin := t.TempDir()
	for name, body := range programs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	dir := t.TempDir()
	if cfg.Local.Path == "" {
		cfg.Local.Path = filepath.Join(dir, "store")
	}
	mgr := backup.New(cfg, logger.New("error", "text"))
	conf := filepath.Join(dir, "uwas.yaml")
	if err := os.WriteFile(conf, []byte("global: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr.SetPaths(conf, "")
	return New(&roundTripDeps{mgr: mgr}), mgr, cfg.Local.Path
}

func call(h http.HandlerFunc, body string) (int, string) {
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	return w.Code, w.Body.String()
}

// F73313: a full backup whose database dump failed was answered like a complete
// one; that it holds no databases was only in the log.
func TestCreateTellsWhatTheBackupLacks(t *testing.T) {
	h, _, _ := gapsHandler(t, config.BackupConfig{}, map[string]string{"mysqldump": "printf -- '-- dump\\n'\n"})
	if code, body := call(h.Create, `{}`); code != 201 || strings.Contains(body, "warnings") {
		t.Fatalf("control: %d %s", code, body)
	}
	h, _, _ = gapsHandler(t, config.BackupConfig{}, nil) // no database on this host
	if code, body := call(h.Create, `{}`); code != 201 || strings.Contains(body, "warnings") {
		t.Fatalf("control: files only: %d %s", code, body)
	}
	t.Log("CONTROL OK")
	h, _, _ = gapsHandler(t, config.BackupConfig{}, map[string]string{"mysqldump": "echo 'Access denied for user root' >&2\nexit 2\n"})
	if code, body := call(h.Create, `{}`); code != 201 || !strings.Contains(body, "warnings") || !strings.Contains(body, "Access denied") {
		t.Errorf("EXPECTED: 201 with a warning naming the missing databases\nACTUAL: %d %s\nPROBLEM CONFIRMED", code, body)
	}
}

// F73312: a restore that left the Docker databases (and refused entries) out
// was answered "restored" with nothing said about them.
func TestRestoreTellsWhatWasNotRestored(t *testing.T) {
	h, _, store := gapsHandler(t, config.BackupConfig{}, nil)
	archive := func(name string, entries ...string) {
		t.Helper()
		if err := os.MkdirAll(store, 0o700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(store, name))
		if err != nil {
			t.Fatal(err)
		}
		gw := gzip.NewWriter(f)
		tw := tar.NewWriter(gw)
		for _, e := range entries {
			if err := tw.WriteHeader(&tar.Header{Name: e, Mode: 0o644, Size: 3}); err != nil {
				t.Fatal(err)
			}
			tw.Write([]byte("x: "))
		}
		tw.Close()
		gw.Close()
		f.Close()
	}
	archive("uwas-backup-a.tar.gz", "config/uwas.yaml")
	if code, body := call(h.Restore, `{"name":"uwas-backup-a.tar.gz"}`); code != 200 || strings.Contains(body, "skipped") {
		t.Fatalf("control: %d %s", code, body)
	}
	t.Log("CONTROL OK")
	archive("uwas-backup-b.tar.gz", "config/uwas.yaml", "databases/docker-shop.sql", "databases/native-all-databases.sql", "config/../../evil")
	code, body := call(h.Restore, `{"name":"uwas-backup-b.tar.gz"}`)
	for _, want := range []string{"skipped", "docker-shop.sql", "native-all-databases.sql", "evil"} {
		if code != 200 || !strings.Contains(body, want) {
			t.Errorf("EXPECTED: 200 naming %q as not restored\nACTUAL: %d %s\nPROBLEM CONFIRMED", want, code, body)
		}
	}
}

// F73314: a destination that cannot be listed looked like one without backups.
func TestListTellsWhichDestinationFailed(t *testing.T) {
	ok := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte("<Code>InvalidAccessKeyId</Code>"))
			return
		}
		w.Write([]byte("<ListBucketResult></ListBucketResult>"))
	}))
	defer srv.Close()
	h, _, _ := gapsHandler(t, config.BackupConfig{S3: config.BackupS3Config{Endpoint: srv.URL, Bucket: "b", AccessKey: "k", SecretKey: "s"}}, nil)
	if code, body := call(h.List, ""); code != 200 || strings.Contains(body, "errors") {
		t.Fatalf("control: %d %s", code, body)
	}
	t.Log("CONTROL OK")
	ok = false
	if code, body := call(h.List, ""); code != 200 || !strings.Contains(body, `"errors":{"s3":`) || !strings.Contains(body, "InvalidAccessKeyId") {
		t.Errorf("EXPECTED: 200 with the s3 failure\nACTUAL: %d %s\nPROBLEM CONFIRMED", code, body)
	}
}
