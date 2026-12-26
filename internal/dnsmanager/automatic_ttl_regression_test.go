package dnsmanager

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// sentTTL returns the TTL the provider got on create and on update.
func sentTTL(t *testing.T, provider string, ttl int) (create, update string) {
	t.Helper()
	if provider == "route53" {
		st := newRRSetStore()
		p := st.provider()
		rec, err := p.CreateRecord("Z", Record{Type: "A", Name: "a.example.com", Content: "1.1.1.1", TTL: ttl})
		if err != nil {
			t.Fatal(err)
		}
		s, _ := st.get("a.example.com.", "A")
		create = fmt.Sprint(s.TTL)
		if _, err := p.UpdateRecord("Z", rec.ID, Record{Type: "A", Name: "a.example.com", Content: "2.2.2.2", TTL: ttl}); err != nil {
			t.Fatal(err)
		}
		s, _ = st.get("a.example.com.", "A")
		return create, fmt.Sprint(s.TTL)
	}
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		m := map[string]any{}
		_ = json.Unmarshal(b, &m)
		if v, ok := m["ttl"]; ok {
			got = fmt.Sprint(v)
		} else {
			got = "provider default"
		}
		_, _ = w.Write([]byte(`{"record":{"id":"r1"},"domain_record":{"id":1}}`))
	}))
	defer srv.Close()
	var p Provider
	if provider == "hetzner" {
		p = newTestHetzner(srv.URL)
	} else {
		d := NewDigitalOcean("tok")
		d.baseURL = srv.URL
		p = d
	}
	rec := Record{Type: "A", Name: "a.example.com", Content: "1.1.1.1", TTL: ttl}
	if _, err := p.CreateRecord("example.com", rec); err != nil {
		t.Fatal(err)
	}
	create = got
	if _, err := p.UpdateRecord("example.com", "1", rec); err != nil {
		t.Fatal(err)
	}
	return create, got
}

// F72893: TTL 0 and 1 mean "automatic" in the API and the dashboard, but only
// Cloudflare reads 1 that way; the others got a record cached for one second.
func TestAutomaticTTLIsNotSentAsOneSecond(t *testing.T) {
	for provider, auto := range map[string]string{"route53": "300", "hetzner": "provider default", "digitalocean": "provider default"} {
		for ttl, want := range map[int]string{0: auto, 1: auto, 60: "60"} {
			if c, u := sentTTL(t, provider, ttl); c != want || u != want {
				t.Errorf("%s ttl %d: create %s, update %s, want %s", provider, ttl, c, u, want)
			}
		}
	}
	// Editing with an automatic TTL keeps the TTL a Route53 set already has.
	st := newRRSetStore(rrsetFixture{Name: "a.example.com.", Type: "A", TTL: 900, Values: []string{"1.1.1.1"}})
	p := st.provider()
	recs, err := p.ListRecords("Z")
	if err != nil || len(recs) != 1 {
		t.Fatal(recs, err)
	}
	if _, err := p.UpdateRecord("Z", recs[0].ID, Record{Type: "A", Name: "a.example.com", Content: "2.2.2.2", TTL: 1}); err != nil {
		t.Fatal(err)
	}
	if s, _ := st.get("a.example.com.", "A"); s.TTL != 900 {
		t.Errorf("ttl = %d, want 900 kept", s.TTL)
	}
}
