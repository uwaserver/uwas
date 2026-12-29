package serverip

import (
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

// F73595: on a dual-stack host whose first detection service failed, the next
// one answered over IPv6 and that address stood where an A record's belongs.
func TestPublicIPPrefersIPv4(t *testing.T) {
	saveAndRestore(t)
	netInterfaces = func() ([]net.Interface, error) { return nil, nil }
	publicIPURLs = []string{"a", "b", "c"}
	for _, tc := range []struct {
		name    string
		answers map[string]string
		want    string
	}{
		{"IPv4 answers later", map[string]string{"b": "2606:4700::1", "c": "8.8.8.8"}, "8.8.8.8"},
		{"IPv6 only", map[string]string{"b": "2606:4700::1", "c": "2606:4700::2"}, "2606:4700::1"},
		{"nothing", nil, ""},
	} {
		httpGet = func(_ *http.Client, url string) (*http.Response, error) {
			body, ok := tc.answers[url]
			if !ok {
				return nil, errors.New("down")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		if got := PublicIP(); got != tc.want {
			t.Errorf("PROBLEM CONFIRMED: %s: PublicIP = %q, want %q", tc.name, got, tc.want)
		}
	}
}
