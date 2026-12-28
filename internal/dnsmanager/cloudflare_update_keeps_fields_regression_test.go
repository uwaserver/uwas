package dnsmanager

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F73410: a record was edited with PUT, which Cloudflare documents as "Overwrite
// DNS Record": the comment and tags the owner had given it were gone after a
// change of its address. PATCH ("Update DNS Record") keeps what is not sent.
func TestCloudflareUpdateKeepsCommentAndTags(t *testing.T) {
	stored := map[string]any{"id": "r1", "type": "A", "name": "a.example.com", "content": "192.0.2.1", "ttl": 1.0,
		"proxied": true, "comment": "do not touch: billing", "tags": []any{"team:ops"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent map[string]any
		if r.Method != http.MethodGet {
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Errorf("body: %v", err)
			}
		}
		switch r.Method {
		case http.MethodPut:
			stored = map[string]any{"id": "r1", "proxied": false, "comment": nil, "tags": []any{}}
			maps.Copy(stored, sent)
		case http.MethodPatch:
			maps.Copy(stored, sent)
		}
		w.Write([]byte(cfResponse(true, stored, "")))
	}))
	t.Cleanup(srv.Close)
	p := newTestCloudflare(srv.URL)

	rec, err := p.UpdateRecord("z1", "r1", Record{Type: "A", Name: "a.example.com", Content: "192.0.2.9", TTL: 300, Proxied: true})
	if err != nil || rec.Content != "192.0.2.9" || rec.TTL != 300 || !rec.Proxied {
		t.Fatalf("control: %+v %v", rec, err)
	}
	t.Log("CONTROL OK")
	if tags, _ := stored["tags"].([]any); stored["comment"] != "do not touch: billing" || len(tags) != 1 {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED comment and tags kept ACTUAL %v", stored)
	}

	// Turning the proxy off has to be said: what is not sent stays as it was.
	for _, typ := range []string{"A", "AAAA", "CNAME", "TXT"} {
		stored["proxied"] = true
		if _, err := p.UpdateRecord("z1", "r1", Record{Type: typ, Name: "a.example.com", Content: "x"}); err != nil {
			t.Fatal(err)
		}
		if stored["proxied"] != false {
			t.Errorf("%s: proxy still on after it was turned off", typ)
		}
	}
	if _, err := p.UpdateRecord("z1", "r1", Record{Type: "SRV", Name: "_x._tcp.example.com", Content: "5 443 h.example.com", Priority: 0}); err != nil {
		t.Fatal(err)
	}
	if data, _ := stored["data"].(map[string]any); data["port"] != 443.0 || stored["priority"] != 0.0 || !strings.Contains(stored["name"].(string), "_x") {
		t.Errorf("SRV record: %v", stored)
	}
}
