package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F72902: a 304 must carry the Vary its 200 has (RFC 9110 §15.4.5), and an
// uncompressed variant must name the negotiated header too.
func TestCompressVaryOnEveryNegotiatedResponse(t *testing.T) {
	h := CompressWith(10, func(r *http.Request) CompressionPolicy {
		return CompressionPolicy{Disabled: r.URL.Path == "/off"}
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(strings.Repeat("a", 100)))
	}))
	for _, c := range []struct {
		name, path string
		headers    []string
		want       string
	}{
		{"compressed", "/", []string{"Accept-Encoding", "gzip"}, "Accept-Encoding"},
		{"not modified", "/", []string{"Accept-Encoding", "gzip", "If-None-Match", `"v1"`}, "Accept-Encoding"},
		{"identity", "/", nil, "Accept-Encoding"},
		{"refused coding", "/", []string{"Accept-Encoding", "gzip;q=0"}, "Accept-Encoding"},
		{"range", "/", []string{"Accept-Encoding", "gzip", "Range", "bytes=0-1"}, "Accept-Encoding"},
		{"upgrade", "/", []string{"Accept-Encoding", "gzip", "Upgrade", "websocket"}, ""},
		{"compression off", "/off", []string{"Accept-Encoding", "gzip"}, ""},
	} {
		r := httptest.NewRequest("GET", c.path, nil)
		for i := 0; i < len(c.headers); i += 2 {
			r.Header.Set(c.headers[i], c.headers[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := strings.Join(w.Header().Values("Vary"), ", "); got != c.want {
			t.Errorf("%s: Vary %q, want %q", c.name, got, c.want)
		}
	}
}
