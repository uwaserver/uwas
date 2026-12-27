package dnsmanager

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// recordWrites answers every write with ok and returns the last request body.
func recordWrites(t *testing.T, ok string) (url string, last func() map[string]any) {
	t.Helper()
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Write([]byte(ok))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() map[string]any { return body }
}

func saveBoth(t *testing.T, p Provider, rec Record, check func(op string)) {
	t.Helper()
	if _, err := p.CreateRecord("example.com", rec); err != nil {
		t.Fatal(err)
	}
	check("create")
	if _, err := p.UpdateRecord("example.com", "7", rec); err != nil {
		t.Fatal(err)
	}
	check("update")
}

// F73060: Cloudflare takes SRV and CAA values only as "data" components; their
// "content" is read-only.
func TestCloudflareSRVAndCAAData(t *testing.T) {
	url, last := recordWrites(t, `{"success":true,"result":{"id":"r1"}}`)
	p := newTestCloudflare(url)
	srv := map[string]any{"priority": 10.0, "weight": 5.0, "port": 5060.0, "target": "sip.example.com"}
	for _, tc := range []struct {
		rec  Record
		want any
	}{
		{Record{Type: "A", Name: "a", Content: "192.0.2.1"}, nil},
		{Record{Type: "SRV", Name: "_sip._tcp", Content: "5 5060 sip.example.com", Priority: 10}, srv},
		{Record{Type: "SRV", Name: "_sip._tcp", Content: "10\t5\t5060\tsip.example.com"}, srv},
		{Record{Type: "SRV", Name: "_sip._tcp", Content: "sip.example.com"}, nil},
		{Record{Type: "SRV", Name: "_sip._tcp", Content: "5 70000 sip.example.com"}, nil},
		{Record{Type: "CAA", Name: "@", Content: `0 issue "letsencrypt.org"`}, map[string]any{"flags": 0.0, "tag": "issue", "value": "letsencrypt.org"}},
		{Record{Type: "caa", Name: "@", Content: "128\tiodef \t mailto:a@example.com"}, map[string]any{"flags": 128.0, "tag": "iodef", "value": "mailto:a@example.com"}},
		{Record{Type: "CAA", Name: "@", Content: `0 issue "ca.example; account=1"`}, map[string]any{"flags": 0.0, "tag": "issue", "value": "ca.example; account=1"}},
	} {
		saveBoth(t, p, tc.rec, func(op string) {
			if got := last()["data"]; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%s %s %q: data = %v, want %v", op, tc.rec.Type, tc.rec.Content, got, tc.want)
			}
		})
	}
}

// F73061: DigitalOcean takes SRV port and weight and CAA flags and tag as
// fields of their own, and lists them that way.
func TestDigitalOceanSRVAndCAAFields(t *testing.T) {
	url, last := recordWrites(t, `{"domain_record":{"id":7}}`)
	p := NewDigitalOcean("t")
	p.baseURL = url
	for _, tc := range []struct {
		rec  Record
		want map[string]any
	}{
		{Record{Type: "MX", Name: "@", Content: "mail.example.com", Priority: 10}, map[string]any{"data": "mail.example.com.", "priority": 10.0}},
		{Record{Type: "SRV", Name: "_sip._tcp", Content: "5 5060 sip.example.com", Priority: 10},
			map[string]any{"data": "sip.example.com.", "priority": 10.0, "weight": 5.0, "port": 5060.0}},
		{Record{Type: "CAA", Name: "@", Content: `0 issue "letsencrypt.org"`},
			map[string]any{"data": "letsencrypt.org.", "flags": 0.0, "tag": "issue"}},
		{Record{Type: "CAA", Name: "@", Content: `0 iodef "mailto:a@example.com"`},
			map[string]any{"data": "mailto:a@example.com", "flags": 0.0, "tag": "iodef"}},
	} {
		saveBoth(t, p, tc.rec, func(op string) {
			for k, want := range tc.want {
				if got := last()[k]; !reflect.DeepEqual(got, want) {
					t.Errorf("%s %s: %s = %v, want %v", op, tc.rec.Type, k, got, want)
				}
			}
		})
	}

	list := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"domain_records":[
			{"id":1,"type":"A","name":"@","data":"192.0.2.1"},
			{"id":2,"type":"SRV","name":"_sip._tcp","data":"sip.example.com","priority":10,"port":5060,"weight":5},
			{"id":3,"type":"CAA","name":"@","data":"letsencrypt.org","flags":0,"tag":"issue"}]}`))
	}))
	defer list.Close()
	p.baseURL = list.URL
	recs, err := p.ListRecords("example.com")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range recs {
		got = append(got, r.Content)
	}
	if want := []string{"192.0.2.1", "5 5060 sip.example.com", `0 issue "letsencrypt.org"`}; !reflect.DeepEqual(got, want) {
		t.Errorf("listed values %q, want %q", got, want)
	}
}

// F73062: an SRV value on Hetzner and Route53 starts with the priority, which
// the panel sends in a field of its own.
func TestSRVPriorityInValue(t *testing.T) {
	for _, tc := range []struct {
		rec  Record
		want string
	}{
		{Record{Type: "MX", Content: "mail.example.com", Priority: 10}, "10 mail.example.com"},
		{Record{Type: "SRV", Content: "5 5060 sip.example.com", Priority: 10}, "10 5 5060 sip.example.com"},
		{Record{Type: "SRV", Content: "5 5060 sip.example.com"}, "0 5 5060 sip.example.com"},
		{Record{Type: "SRV", Content: "20 5 5060 sip.example.com", Priority: 10}, "20 5 5060 sip.example.com"},
		{Record{Type: "SRV", Content: "sip.example.com", Priority: 10}, "sip.example.com"},
	} {
		url, last := recordWrites(t, `{"record":{"id":"7"}}`)
		h := NewHetzner("t")
		h.baseURL = url
		saveBoth(t, h, tc.rec, func(op string) {
			if got := last()["value"]; got != tc.want {
				t.Errorf("hetzner %s %s %q: value %q, want %q", op, tc.rec.Type, tc.rec.Content, got, tc.want)
			}
		})
	}
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := new(strings.Builder)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		sent = b.String()
		w.Write([]byte(`<ChangeResourceRecordSetsResponse/>`))
	}))
	defer srv.Close()
	r := NewRoute53("a", "s", "")
	r.baseURL = srv.URL
	if _, err := r.CreateRecord("Z1", Record{Type: "SRV", Name: "_sip._tcp.example.com", Content: "5 5060 sip.example.com", Priority: 10}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, "<Value>10 5 5060 sip.example.com</Value>") {
		t.Errorf("route53 request %s", sent)
	}
}
