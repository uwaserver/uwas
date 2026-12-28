package respond

import (
	"errors"
	"io"
	"net/http"
	"time"
)

// UploadIdleTimeout is how long an upload may go without a byte. A variable for
// tests.
var UploadIdleTimeout = 30 * time.Second

// AllowSlowUpload lets the body of r take as long as it keeps moving. The admin
// server's ReadTimeout and WriteTimeout count from the start of the request and
// cover the whole body, so an upload far below its size limit failed on an
// ordinary line (F73464, F73521). Call it only for callers already authorized,
// after limiting the size of the body.
func AllowSlowUpload(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	// Not at the end of the body: a multipart form is done before it gets there.
	_ = rc.SetWriteDeadline(time.Time{})
	r.Body = &uploadBody{ReadCloser: r.Body, rc: rc}
}

type uploadBody struct {
	io.ReadCloser
	rc *http.ResponseController
}

func (u *uploadBody) Read(p []byte) (int, error) {
	_ = u.rc.SetReadDeadline(time.Now().Add(UploadIdleTimeout))
	n, err := u.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		_ = u.rc.SetReadDeadline(time.Time{})
	}
	return n, err
}
