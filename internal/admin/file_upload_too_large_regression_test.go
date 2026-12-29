package admin

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type zeroBytes struct{}

func (zeroBytes) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func uploadZeros(s *Server, size int64) *httptest.ResponseRecorder {
	const b = "ap-boundary"
	body := io.MultiReader(strings.NewReader("--"+b+"\r\nContent-Disposition: form-data; name=\"file\"; filename=\"big.bin\"\r\n\r\n"),
		io.LimitReader(zeroBytes{}, size), strings.NewReader("\r\n--"+b+"--\r\n"))
	req := httptest.NewRequest("POST", "/api/v1/files/example.com/upload", body)
	req.Header.Set("Content-Type", "multipart/form-data; boundary="+b)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	return rec
}

// F73767: an upload over the request limit was answered 400 "parse form:
// multipart: NextPart: http: request body too large", without the limit.
func TestOversizedUploadNamesTheLimit(t *testing.T) {
	s, _ := testServerWithRoot(t)
	if rec := uploadZeros(s, 1<<10); rec.Code != http.StatusOK {
		t.Fatalf("control: small upload = %d %s", rec.Code, rec.Body)
	}
	t.Log("CONTROL OK")
	rec := uploadZeros(s, 101<<20)
	t.Logf("EXPECTED: 413 naming 50 MB per file\nACTUAL: %d %s", rec.Code, rec.Body)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "50 MB") {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
