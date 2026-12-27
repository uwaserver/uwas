package files

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F73258: saving a file over the request limit was answered "invalid JSON".
func TestWriteTooLargeSaysSo(t *testing.T) {
	h := New(uploadCleanupDeps{root: t.TempDir()})
	save := func(size int) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"path":"a.sql","content":"`+strings.Repeat("x", size)+`"}`))
		r.SetPathValue("domain", "example.com")
		w := httptest.NewRecorder()
		h.Write(w, r)
		return w
	}
	if w := save(1 << 20); w.Code != http.StatusOK {
		t.Fatalf("control: %d %s", w.Code, w.Body)
	}
	t.Log("CONTROL OK")
	if w := save(11 << 20); w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "10 MB") {
		t.Errorf("EXPECTED: 413 naming the 10 MB limit\nACTUAL: %d %s\nPROBLEM CONFIRMED", w.Code, w.Body)
	}
}
