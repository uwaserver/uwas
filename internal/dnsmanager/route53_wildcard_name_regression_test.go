package dnsmanager

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// F73377: Route 53 spells "*" as \052, and the record list showed that.
func TestRoute53ListsWildcardNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`<R><ResourceRecordSets>
<ResourceRecordSet><Name>www.example.com.</Name><Type>A</Type><TTL>300</TTL><ResourceRecords><ResourceRecord><Value>192.0.2.1</Value></ResourceRecord></ResourceRecords></ResourceRecordSet>
<ResourceRecordSet><Name>\052.example.com.</Name><Type>A</Type><TTL>300</TTL><ResourceRecords><ResourceRecord><Value>192.0.2.1</Value></ResourceRecord></ResourceRecords></ResourceRecordSet>
</ResourceRecordSets></R>`))
	}))
	defer srv.Close()
	p := NewRoute53("a", "s", "")
	p.baseURL = srv.URL
	recs, err := p.ListRecords("Z1")
	if err != nil || len(recs) != 2 || recs[0].Name != "www.example.com" {
		t.Fatalf("control: %+v %v", recs, err)
	}
	t.Log("CONTROL OK")
	if recs[1].Name != "*.example.com" {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED *.example.com ACTUAL %s", recs[1].Name)
	}
}
