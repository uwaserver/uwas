package backup

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #125: a site backup (files + domain config + database) could be created
// but not taken off the server; there was no download endpoint.
func TestDownloadStreamsADomainBackup(t *testing.T) {
	store := t.TempDir()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.php"), []byte("<?php echo 'hi';"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newRoundTripHandler(t, store, root)

	rec := httptest.NewRecorder()
	h.DomainBackup(rec, httptest.NewRequest(http.MethodPost, "/api/v1/backups/domain", strings.NewReader(`{"domain":"example.com"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("domain backup: %d %s", rec.Code, rec.Body)
	}
	var info struct{ Name string }
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/backups/"+info.Name+"/download", nil)
	req.SetPathValue("name", info.Name)
	rec = httptest.NewRecorder()
	h.Download(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("download: %d %s", rec.Code, rec.Body)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="`+info.Name+`"` {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if rec.Header().Get("Content-Length") == "" {
		t.Error("Content-Length missing for a local archive")
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	found := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Name == "site/index.php" {
			found = true
		}
	}
	if !found {
		t.Error("archive has no site/index.php")
	}
}

func TestDownloadRefusesBadNamesAndNonArchives(t *testing.T) {
	store := t.TempDir()
	if err := os.Mkdir(filepath.Join(store, "adir"), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newRoundTripHandler(t, store, t.TempDir())
	cases := map[string]int{
		"..":             http.StatusBadRequest,
		"a\\b":           http.StatusBadRequest,
		"missing.tar.gz": http.StatusNotFound,
		"adir":           http.StatusNotFound,
	}
	for name, want := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/backups/x/download", nil)
		req.SetPathValue("name", name)
		rec := httptest.NewRecorder()
		h.Download(rec, req)
		if rec.Code != want {
			t.Errorf("%q: status %d, want %d (%s)", name, rec.Code, want, rec.Body)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/backups/x/download?provider=nope", nil)
	req.SetPathValue("name", "a.tar.gz")
	rec := httptest.NewRecorder()
	h.Download(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unknown provider: %d", rec.Code)
	}
}

type pinDeniedDeps struct{ roundTripDeps }

func (*pinDeniedDeps) RequirePin(w http.ResponseWriter, _ *http.Request) bool {
	http.Error(w, `{"error":"pin_required"}`, http.StatusForbidden)
	return false
}

// Archives hold API keys and TLS private keys: no PIN, no bytes.
func TestDownloadRequiresPin(t *testing.T) {
	store := t.TempDir()
	if err := os.WriteFile(filepath.Join(store, "uwas-backup-1.tar.gz"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := newRoundTripHandler(t, store, t.TempDir())
	h := New(&pinDeniedDeps{roundTripDeps{mgr: base.deps.BackupManager()}})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/backups/uwas-backup-1.tar.gz/download", nil)
	req.SetPathValue("name", "uwas-backup-1.tar.gz")
	rec := httptest.NewRecorder()
	h.Download(rec, req)
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("status %d body %q", rec.Code, rec.Body)
	}
}
