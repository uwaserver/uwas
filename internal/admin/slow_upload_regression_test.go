package admin

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// slowUploadBody hands out its data in ten parts, one every gap.
type slowUploadBody struct {
	data []byte
	part int
	gap  time.Duration
}

func (s *slowUploadBody) Read(p []byte) (int, error) {
	if len(s.data) == 0 {
		return 0, io.EOF
	}
	time.Sleep(s.gap)
	n := copy(p, s.data[:min(s.part, len(s.data))])
	s.data = s.data[n:]
	return n, nil
}

// F73521: the admin server's ReadTimeout (30 s) covers the whole body, so file
// manager uploads (100 MB) and cPanel archives (10 GB) failed on ordinary lines.
func TestSlowUploadsReachTheirHandlers(t *testing.T) {
	s, _ := testServerWithRoot(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /files/{domain}", func(w http.ResponseWriter, r *http.Request) {
		s.handleFileUpload(w, withAdminContext(r))
	})
	mux.HandleFunc("POST /cpanel", func(w http.ResponseWriter, r *http.Request) { s.handleMigrateCPanel(w, withAdminContext(r)) })
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.ReadTimeout = 400 * time.Millisecond
	srv.Config.WriteTimeout = 700 * time.Millisecond // the answer comes after the upload
	srv.Start()
	defer srv.Close()

	post := func(path, field string, content []byte, gap time.Duration) string {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile(field, "a.tar.gz")
		fw.Write(content)
		mw.Close()
		resp, err := http.Post(srv.URL+path, mw.FormDataContentType(),
			&slowUploadBody{data: body.Bytes(), part: body.Len()/10 + 1, gap: gap})
		if err != nil {
			return err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.Status + " " + string(b)
	}
	for _, c := range []struct{ path, field string }{{"/files/example.com", "file"}, {"/cpanel", "backup"}} {
		archive := cpanelUploadarchive(t)
		if got := post(c.path, c.field, archive, 0); got[:3] != "200" {
			t.Fatalf("control %s: %s", c.path, got)
		}
		if got := post(c.path, c.field, archive, 100*time.Millisecond); got[:3] != "200" {
			t.Errorf("%s: EXPECTED: 200 ACTUAL: %s", c.path, got)
		}
	}
}
