package preview

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type faultBodyF73879 struct {
	done bool
	err  error
}

func (s *faultBodyF73879) Read(p []byte) (int, error) {
	if s.done {
		return 0, io.EOF
	}
	s.done = true
	return copy(p, "prefix"), s.err
}
func TestPreviewHTTPF73877(t *testing.T) {

	rw := NewRewriter([]string{"site.test"}, "site.test", true, "p-token.preview.test")
	payload := []byte("{\"url\":\"http://p-token.preview.test/x\"}")
	plain := httptest.NewRequest("POST", "http://p-token.preview.test/", bytes.NewReader(payload))
	plain.Header.Set("Content-Type", "application/json")
	changed, err := io.ReadAll(PrepareRequest(plain, rw, "site.test", true).Body)
	if err != nil || !strings.Contains(string(changed), "https://site.test/x") {
		t.Fatal("control", err, string(changed))
	}

	var buf bytes.Buffer
	z, err := gzip.NewWriterLevel(&buf, gzip.NoCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = z.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	encoded := append([]byte(nil), buf.Bytes()...)
	check, err := gzip.NewReader(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal("fixture", err)
	}
	decoded, err := io.ReadAll(check)
	check.Close()
	if err != nil || !bytes.Equal(decoded, payload) {
		t.Fatal("fixture", err)
	}
	r := httptest.NewRequest("POST", "http://p-token.preview.test/", bytes.NewReader(encoded))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Content-Encoding", "gzip")
	got, err := io.ReadAll(PrepareRequest(r, rw, "site.test", true).Body)
	if err != nil {
		t.Fatal(err)
	}
	same := bytes.Equal(got, encoded)
	t.Log("EXPECTED: compressed bytes unchanged ACTUAL:", same)
	if !same {
		t.Fatal("compressed request bytes changed")
	}

}
func TestPreviewHTTPF73878(t *testing.T) {

	rw := testRewriter()
	get := httptest.NewRecorder()
	g := NewResponseWriter(get, rw, http.MethodGet)
	g.Header().Set("Content-Type", "image/png")
	g.Header().Set("Content-Length", "512")
	g.WriteHeader(200)
	g.Finish()
	if get.Result().Header.Get("Content-Length") != "512" {
		t.Fatal("control")
	}

	rec := httptest.NewRecorder()
	p := NewResponseWriter(rec, rw, http.MethodHead)
	p.Header().Set("Content-Type", "image/png")
	p.Header().Set("Content-Length", "512")
	p.WriteHeader(200)
	p.Finish()
	got := rec.Result().Header.Get("Content-Length")
	t.Log("EXPECTED: binary HEAD length512 ACTUAL:", got)
	if got != "512" {
		t.Fatalf("binary HEAD length = %q, want 512", got)
	}

}
func TestPreviewHTTPF73879(t *testing.T) {

	rw := testRewriter()
	fault := errors.New("body read failed")
	control := httptest.NewRequest("POST", "http://"+ph+"/", nil)
	control.Body = io.NopCloser(&faultBodyF73879{err: fault})
	control.ContentLength = -1
	control.Header.Set("Content-Type", "application/octet-stream")
	_, err := io.ReadAll(PrepareRequest(control, rw, "example.com", true).Body)
	if !errors.Is(err, fault) {
		t.Fatal("control", err)
	}

	r := httptest.NewRequest("POST", "http://"+ph+"/", nil)
	r.Body = io.NopCloser(&faultBodyF73879{err: fault})
	r.ContentLength = -1
	r.Header.Set("Content-Type", "text/plain")
	got, err := io.ReadAll(PrepareRequest(r, rw, "example.com", true).Body)
	t.Log("EXPECTED: original read error ACTUAL:", err, "bytes:", string(got))
	if !errors.Is(err, fault) {
		t.Fatalf("body read error = %v, want %v", err, fault)
	}

}
