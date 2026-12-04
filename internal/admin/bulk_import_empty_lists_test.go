package admin

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// The bulk-import answer used to carry JSON null for "added" or "skipped"
// when the list was empty (nil Go slices). The dashboard reads .length on both,
// so importing only new hosts (skipped == null) or only existing ones
// (added == null) threw and left the domain list stale. Lists must be arrays.
func TestBulkImportEmptyListsAreArrays(t *testing.T) {
	cases := []struct {
		name  string
		hosts []string
	}{
		{"only new hosts, nothing skipped", []string{"fresh-one.org", "fresh-two.org"}},
		{"only existing host, nothing added", []string{"existing.org"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, dir := bulkImportTestServer(t)
			var body strings.Builder
			body.WriteString(`{"domains":[`)
			for i, h := range tc.hosts {
				if i > 0 {
					body.WriteString(",")
				}
				body.WriteString(`{"host":"` + h + `","type":"static","root":"` + dir + `"}`)
			}
			body.WriteString(`]}`)

			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/domains/import", strings.NewReader(body.String()))))
			if rec.Code != 200 {
				t.Fatalf("invalid proof: status %d %s", rec.Code, rec.Body.String())
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"added", "skipped"} {
				raw, ok := got[key]
				if !ok || string(raw) == "null" {
					t.Errorf("%q = %s, want a JSON array", key, raw)
				}
			}
		})
	}
}
