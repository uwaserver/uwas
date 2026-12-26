package backup

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73012: a remote archive has no Content-Length, so when the provider broke
// off half way the chunked response was closed normally and the client saved a
// cut archive as a complete download.
func TestDownloadAbortsWhenProviderBreaksOff(t *testing.T) {
	const full = "0123456789abcdefghij"
	cut := false
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "20")
		if cut {
			io.WriteString(w, full[:10])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		io.WriteString(w, full)
	}))
	defer s3.Close()
	mgr := backup.New(config.BackupConfig{Enabled: true, Keep: 7,
		Local: config.BackupLocalConfig{Path: t.TempDir()},
		S3:    config.BackupS3Config{Endpoint: s3.URL, Bucket: "b", Region: "us-east-1", AccessKey: "k", SecretKey: "s"},
	}, logger.New("error", "text"))
	h := New(&roundTripDeps{mgr: mgr})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/backups/{name}/download", h.Download)
	admin := httptest.NewServer(mux)
	defer admin.Close()

	get := func() (string, error) {
		resp, err := http.Get(admin.URL + "/api/v1/backups/a.tar.gz/download?provider=s3")
		if err != nil {
			return "", err // cut before the headers were flushed
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("status %d: %s", resp.StatusCode, b)
		}
		b, err := io.ReadAll(resp.Body)
		return string(b), err
	}
	if body, err := get(); err != nil || body != full {
		t.Fatalf("control: complete archive: %q, %v", body, err)
	}
	cut = true
	body, err := get()
	if !strings.HasPrefix(full, body) {
		t.Fatalf("unexpected body %q", body)
	}
	if err == nil {
		t.Errorf("a cut archive (%d of %d bytes) was served as a complete download", len(body), len(full))
	}
}
