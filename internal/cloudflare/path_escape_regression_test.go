package cloudflare

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// F72739: cloudflare.Client must PathEscape accountID, tunnelID, zoneID, and recordID.
func TestClientEscapesPathSegments(t *testing.T) {
	var paths []string
	orig := http.DefaultTransport
	http.DefaultTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"success":true,"result":{}}`)),
		}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = orig })

	c := New("tok", "../acct")
	_ = c.DeleteTunnel("../tun")
	_ = c.DeleteDNSRecord("z1", "../../victim/dns_records/r1")

	if len(paths) != 2 {
		t.Fatalf("got %d paths, want 2: %v", len(paths), paths)
	}
	for _, p := range paths {
		if strings.Contains(p, "/../") {
			t.Errorf("unescaped path traversal in %q", p)
		}
	}
}
