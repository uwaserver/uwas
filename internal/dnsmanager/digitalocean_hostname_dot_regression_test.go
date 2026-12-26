package dnsmanager

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F72990: DigitalOcean refuses a CNAME, MX or NS value without a trailing dot
// ("Data needs to end with a dot (.)"), also when an update only changes the
// TTL. Its record list returns the value without the dot.
func TestDigitalOceanHostnameValuesEndWithDot(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Type, Data string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = body.Data
		if body.Type != "A" && body.Type != "TXT" && body.Data != "@" && !strings.HasSuffix(body.Data, ".") {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"id":"unprocessable_entity","message":"Data needs to end with a dot (.)"}`))
			return
		}
		_, _ = w.Write([]byte(`{"domain_record":{"id":1}}`))
	}))
	defer srv.Close()
	p := newTestDigitalOcean(srv.URL)

	for _, tc := range []struct{ typ, in, want string }{
		{"A", "192.0.2.1", "192.0.2.1"}, // controls
		{"TXT", "v=spf1 include:example.net", "v=spf1 include:example.net"},
		{"CNAME", "host.example.net.", "host.example.net."},
		{"CNAME", "@", "@"},
		{"CNAME", "host.example.net", "host.example.net."},
		{"cname", "host.example.net", "host.example.net."},
		{"MX", "mail.example.net", "mail.example.net."},
		{"NS", "ns1.example.net", "ns1.example.net."},
	} {
		rec := Record{Type: tc.typ, Name: "x", Content: tc.in, TTL: 300}
		if _, err := p.CreateRecord("example.com", rec); err != nil || got != tc.want {
			t.Errorf("create %s %q: EXPECTED: %q, no error  ACTUAL: %q, %v", tc.typ, tc.in, tc.want, got, err)
		}
		if _, err := p.UpdateRecord("example.com", "1", rec); err != nil || got != tc.want {
			t.Errorf("update %s %q: EXPECTED: %q, no error  ACTUAL: %q, %v", tc.typ, tc.in, tc.want, got, err)
		}
	}
}
