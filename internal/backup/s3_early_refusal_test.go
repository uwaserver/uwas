package backup

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// S3 refuses a wrong bucket without reading the file. The upload broke off with
// "broken pipe", and the reason was lost.
func TestS3UploadReportsAnEarlyRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Expect") != "100-continue" {
			t.Error("the file is sent without asking first")
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<Error><Code>NoSuchBucket</Code></Error>"))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "b")
	if err := os.WriteFile(path, make([]byte, 16<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	p := NewS3Provider(srv.URL, "nope", "k", "s", "")
	err = p.Upload(context.Background(), "uwas-backup-1.tar.gz", f)
	if err == nil || !strings.Contains(err.Error(), "NoSuchBucket") {
		t.Errorf("error = %v, want the server's reason", err)
	}
}
