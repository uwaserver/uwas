package admin

import (
	"net/http"
	"path/filepath"
	"testing"
)

// A webhook create must refuse custom headers that net/http will not send
// (F70600) and names that collapse into one header (F70601): either way the
// stored webhook could never deliver what was configured.
func TestWebhookCreateRejectsUnsendableHeaders(t *testing.T) {
	cases := []struct {
		name    string
		headers string
		ok      bool
	}{
		{"space in name", `{"X Token":"abc"}`, false},
		{"colon in name", `{"X-Token:":"abc"}`, false},
		{"empty name", `{"":"abc"}`, false},
		{"NUL in value", `{"X-Token":"a\u0000b"}`, false},
		{"DEL in value", `{"X-Token":"a\u007fb"}`, false},
		{"case-only duplicate", `{"X-Token":"a","x-token":"b"}`, false},
		{"valid", `{"X-Token":"abc 123"}`, true},
		{"tab and UTF-8 in value", `{"X-Token":"a\tcafé"}`, true},
		{"distinct names", `{"X-Token":"a","X-Other":"b"}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer()
			s.SetConfigPath(filepath.Join(t.TempDir(), "uwas.yaml"))
			code := webhookCall(t, s, true, `{"url":"https://93.184.216.34/hook","headers":`+tc.headers+`}`)
			n := len(s.config.Global.Webhooks)
			if tc.ok && (code != http.StatusOK || n != 1) {
				t.Fatalf("create = %d, stored %d; want 200, 1", code, n)
			}
			if !tc.ok && (code != http.StatusBadRequest || n != 0) {
				t.Fatalf("create = %d, stored %d; want 400, 0", code, n)
			}
		})
	}
}
