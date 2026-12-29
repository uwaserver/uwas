package dnsmanager

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// F73532: the panel asks for "@ or subdomain" as the name of a new record. The
// other providers take that; to Route 53 it went out as "@." and "www.", names
// outside the zone, which it refuses.
func TestRoute53RelativeNames(t *testing.T) {
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte(`<R><HostedZones><HostedZone><Id>/hostedzone/Z1</Id><Name>example.com.</Name></HostedZone></HostedZones></R>`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		if m := regexp.MustCompile(`<Name>(.*?)</Name>`).FindSubmatch(b); m != nil {
			sent = string(m[1])
		}
		w.Write([]byte(`<R/>`))
	}))
	defer srv.Close()
	p := newTestRoute53(srv.URL)
	zone, err := p.FindZoneByDomain("example.com")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"www.example.com":  "www.example.com.", // control
		"example.com":      "example.com.",
		"WWW.Example.com.": "WWW.Example.com.",
		"@":                "example.com.",
		"www":              "www.example.com.",
		"*":                "*.example.com.",
		"mail._domainkey":  "mail._domainkey.example.com.",
		"notexample.com":   "notexample.com.example.com.", // as Cloudflare reads it
		"www.other.org.":   "www.other.org.",              // absolute: left to the API
	} {
		sent = ""
		rec, err := p.CreateRecord(zone.ID, Record{Type: "A", Name: name, Content: "192.0.2.1"})
		if err != nil || sent != want {
			t.Errorf("name %q: sent %q (%v), want %q", name, sent, err, want)
			continue
		}
		if !strings.HasPrefix(rec.ID, want+":A:") || rec.Name != strings.TrimSuffix(want, ".") {
			t.Errorf("name %q: answered %q %q", name, rec.Name, rec.ID)
		}
	}
}
