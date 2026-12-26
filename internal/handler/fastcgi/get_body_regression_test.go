package fastcgi

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
)

// sendPHPBody sends method+body through a real HTTP server in front of the
// handler and returns the CONTENT_LENGTH and stdin the FastCGI side saw.
func sendPHPBody(t *testing.T, method string, body io.Reader) (string, string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	out := captureFCGI(t, ln)
	h := New(logger.New("error", "text"))
	d := &config.Domain{Host: "php.test", Root: "/var/www", Type: "php", PHP: config.PHPConfig{FPMAddress: ln.Addr().String(), IndexFiles: []string{"index.php"}}}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := router.AcquireContext(w, r)
		defer router.ReleaseContext(ctx)
		ctx.DocumentRoot = "/var/www"
		ctx.ResolvedPath = "/var/www/api.php"
		h.Serve(ctx, d)
	}))
	defer front.Close()
	req, _ := http.NewRequest(method, front.URL+"/api.php", body)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	r := <-out
	return r[0], r[1]
}

// F72882: the body of a GET request was announced to PHP in CONTENT_LENGTH but
// never sent, so php://input was empty (RFC 3875 section 4.2: the script must be
// able to read CONTENT_LENGTH bytes).
func TestGetRequestBodyReachesPHP(t *testing.T) {
	const q = `{"query":1}`
	chunked := func() io.Reader { return io.MultiReader(strings.NewReader(q)) } // hides the length
	for _, tc := range []struct {
		name, method string
		body         io.Reader
		cl, stdin    string
	}{
		{"POST", "POST", strings.NewReader(q), "11", q},
		{"GET with a body", "GET", strings.NewReader(q), "11", q},
		{"GET with a chunked body", "GET", chunked(), "11", q},
		{"plain GET", "GET", nil, "", ""},
		{"plain HEAD", "HEAD", nil, "", ""},
	} {
		if cl, in := sendPHPBody(t, tc.method, tc.body); cl != tc.cl || in != tc.stdin {
			t.Errorf("%s: CONTENT_LENGTH=%q stdin=%q, want %q %q", tc.name, cl, in, tc.cl, tc.stdin)
		}
	}
}
