package dnsmanager

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// F72739 & F72740: CloudflareProvider must escape zoneID in List/Create and
// match hostnames case-insensitively without trailing dots in SyncDomainToIP.
func TestCloudflareEscapesZoneIDAndSyncsCaseInsensitive(t *testing.T) {
	var paths []string
	var created, updated int
	orig := http.DefaultTransport
	http.DefaultTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/client/v4/zones") && !strings.Contains(r.URL.Path, "dns_records"):
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(`{"success":true,"result":[{"id":"z1","name":"example.com"}]}`))}, nil
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/dns_records"):
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(`{"success":true,"result":[{"id":"r1","type":"A","name":"sub.example.com","content":"1.1.1.1","ttl":1}]}`))}, nil
		case r.Method == "PATCH":
			updated++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(`{"success":true,"result":{"id":"r1","type":"A","name":"sub.example.com","content":"1.2.3.4","ttl":1}}`))}, nil
		case r.Method == "POST":
			created++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(`{"success":true,"result":{"id":"r2"}}`))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(`{"success":true,"result":{}}`))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = orig })

	cf := NewCloudflare("tok")
	_, _ = cf.CreateRecord("../victim", Record{Type: "A", Name: "a.test", Content: "1.2.3.4"})
	if len(paths) == 0 || !strings.Contains(paths[0], "..%2Fvictim") {
		t.Fatalf("CreateRecord did not escape zoneID: %v", paths)
	}

	created, updated = 0, 0
	if err := cf.SyncDomainToIP("Sub.Example.COM.", "1.2.3.4"); err != nil {
		t.Fatal(err)
	}
	if updated != 1 || created != 0 {
		t.Fatalf("SyncDomainToIP updated=%d created=%d, want 1/0", updated, created)
	}
}

// F72739: HetznerProvider must QueryEscape zoneID in ListRecords.
func TestHetznerEscapesQueryInListRecords(t *testing.T) {
	var listURI string
	orig := http.DefaultTransport
	http.DefaultTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" && r.URL.Path == "/api/v1/records" {
			listURI = r.URL.RequestURI()
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(`{"records":[],"meta":{"pagination":{"last_page":1}}}`))}, nil
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(bytes.NewBufferString(`{}`))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = orig })

	hz := NewHetzner("tok")
	_, _ = hz.ListRecords("z1&per_page=1")
	if !strings.Contains(listURI, "z1%26per_page%3D1") {
		t.Errorf("ListRecords did not escape zoneID: %q", listURI)
	}
}
