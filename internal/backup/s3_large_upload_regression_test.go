//go:build unix

package backup

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeLargeS3 applies S3's limits: 5 GiB for one PUT and for one part.
type fakeLargeS3 struct {
	mu       sync.Mutex
	parts    map[int]int64
	complete string
	aborted  bool
	failPart int
}

func (f *fakeLargeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch {
	case r.Method == http.MethodPut:
		if r.ContentLength < 0 || r.ContentLength > 5<<30 {
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, "<Error><Code>EntityTooLarge</Code></Error>")
			return
		}
		n, _ := io.Copy(io.Discard, r.Body)
		part, _ := strconv.Atoi(q.Get("partNumber"))
		f.mu.Lock()
		defer f.mu.Unlock()
		if part != 0 && part == f.failPart {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		f.parts[part] = n
		w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, part))
	case r.Method == http.MethodPost && q.Has("uploads"):
		io.WriteString(w, `<InitiateMultipartUploadResult><UploadId>id/1+2</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == http.MethodPost && q.Get("uploadId") == "id/1+2":
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.complete = string(b)
		f.mu.Unlock()
		io.WriteString(w, `<CompleteMultipartUploadResult/>`)
	case r.Method == http.MethodDelete && q.Get("uploadId") == "id/1+2":
		f.mu.Lock()
		f.aborted = true
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func sparseFile(t *testing.T, size int64) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "a"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := f.Truncate(size); err != nil {
		t.Skip("no sparse files here:", err)
	}
	return f
}

// F73316: S3 takes at most 5 GiB in one PUT, so every backup over that size was
// built, sent and refused; it needs a multipart upload.
func TestS3UploadOverFiveGiB(t *testing.T) {
	fake := &fakeLargeS3{parts: map[int]int64{}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	p := NewS3Provider(srv.URL, "b", "k", "s", "")
	up := func(size int64) error {
		f := sparseFile(t, size)
		return p.Upload(context.Background(), "uwas-backup-1.tar.gz", &progressReader{r: f, touch: func() {}, file: f})
	}
	if err := up(1 << 20); err != nil || fake.parts[0] != 1<<20 {
		t.Fatalf("control: %v, %v", err, fake.parts)
	}
	t.Log("CONTROL OK")
	const size = 5<<30 + 1
	fake.parts = map[int]int64{}
	if err := up(size); err != nil {
		t.Fatalf("EXPECTED: a 5 GiB + 1 byte backup is stored\nACTUAL: %v\nPROBLEM CONFIRMED", err)
	}
	var total int64
	for _, n := range fake.parts {
		total += n
	}
	var done struct {
		Part []struct {
			PartNumber int
			ETag       string
		}
	}
	if err := xml.Unmarshal([]byte(fake.complete), &done); err != nil || total != size || len(done.Part) != len(fake.parts) {
		t.Fatalf("stored %d bytes in %d parts, completed with %q (%v)", total, len(fake.parts), fake.complete, err)
	}
	for i, pt := range done.Part {
		if pt.PartNumber != i+1 || pt.ETag != fmt.Sprintf(`"etag-%d"`, i+1) {
			t.Fatalf("part %d completed as %+v", i+1, pt)
		}
	}
}

// The parts of a failed upload are aborted, or S3 bills them unseen.
func TestS3FailedPartAbortsTheUpload(t *testing.T) {
	fake := &fakeLargeS3{parts: map[int]int64{}, failPart: 1}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	f := sparseFile(t, 5<<30+1)
	err := NewS3Provider(srv.URL, "b", "k", "s", "").Upload(context.Background(), "a", &progressReader{r: f, touch: func() {}, file: f})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if err == nil || !fake.aborted || fake.complete != "" {
		t.Fatalf("err = %v, aborted = %v, completed = %q", err, fake.aborted, fake.complete)
	}
}
