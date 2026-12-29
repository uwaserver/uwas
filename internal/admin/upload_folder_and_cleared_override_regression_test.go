package admin

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
)

// F73750: "path" is the folder of an upload. The dashboard sent folder plus
// file name, which this handler takes for a folder to create.
func TestUploadPathIsTheFolder(t *testing.T) {
	s, root := testServerWithRoot(t)
	put := func(path string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("path", path)
		fw, _ := mw.CreateFormFile("file", "logo.png")
		_, _ = fw.Write([]byte("png"))
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/api/v1/files/example.com/upload", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := put("logo.png"); rec.Code != http.StatusOK {
		t.Fatalf("path=file name: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(root, "logo.png", "logo.png")); err != nil {
		t.Fatalf("path=file name was not taken for a folder: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "logo.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "logo.png"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := put("logo.png"); rec.Code == http.StatusOK {
		t.Fatal("path=file name replaced an existing file")
	}
	if rec := put("."); rec.Code != http.StatusOK {
		t.Fatalf("path=folder: %d %s", rec.Code, rec.Body)
	}
	if got, err := os.ReadFile(filepath.Join(root, "logo.png")); err != nil || string(got) != "png" {
		t.Fatalf("path=folder stored %q, %v", got, err)
	}
}

// F73753: taking the last override away must reach the domain file, or it is
// back after a restart.
func TestClearedOverrideLeavesTheDomainFile(t *testing.T) {
	srv, dir := newPHPOverrideServer(t)
	stored := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "domains.d", "example.com.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	put := func(value string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPut, "/api/v1/php/domains/example.com/config", strings.NewReader(`{"key":"memory_limit","value":"`+value+`"}`))
		r = r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: "u", Username: "u", Role: auth.RoleAdmin, Enabled: true}))
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("put %q = %d %s", value, rec.Code, rec.Body)
		}
	}
	put("512M")
	if !strings.Contains(stored(), "memory_limit: 512M") {
		t.Fatalf("control: override not stored:\n%s", stored())
	}
	put("")
	if strings.Contains(stored(), "memory_limit") {
		t.Fatalf("PROBLEM CONFIRMED: the cleared override is still stored:\n%s", stored())
	}
}
