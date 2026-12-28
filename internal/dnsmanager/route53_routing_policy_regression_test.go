package dnsmanager

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F73482: record sets with a routing policy (weighted, latency, ...) share one
// name and type and differ in SetIdentifier, which UWAS neither read nor sent.
// Route 53 refused every change with "but it was not found", after five tries,
// and a list cut between two of them started again at the first.
func TestRoute53RoutingPolicySets(t *testing.T) {
	const set = `<ResourceRecordSet><Name>%N.</Name><Type>A</Type>%I<TTL>60</TTL><ResourceRecords><ResourceRecord><Value>%V</Value></ResourceRecord></ResourceRecords></ResourceRecordSet>`
	rrset := func(name, id, value string) string {
		if id != "" {
			id = "<SetIdentifier>" + id + "</SetIdentifier><Weight>10</Weight>"
		}
		return strings.NewReplacer("%N", name, "%I", id, "%V", value).Replace(set)
	}
	posts, gets := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), "<Name>w.example.com.</Name>") {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `<InvalidChangeBatch><Messages><Message>Tried to delete resource record set [name='w.example.com.', type='A'] but it was not found</Message></Messages></InvalidChangeBatch>`)
			}
			return
		}
		gets++
		page, more := rrset("plain.example.com", "", "192.0.2.1")+rrset("w.example.com", "blue", "192.0.2.10"),
			`<IsTruncated>true</IsTruncated><NextRecordName>w.example.com.</NextRecordName><NextRecordType>A</NextRecordType><NextRecordIdentifier>green</NextRecordIdentifier>`
		if q := r.URL.Query(); q.Get("name") != "" {
			more = `<IsTruncated>false</IsTruncated>`
			page = rrset("w.example.com", "green", "192.0.2.11")
			if q.Get("identifier") != "green" { // what AWS does without it
				page = rrset("w.example.com", "blue", "192.0.2.10") + page
			}
		}
		io.WriteString(w, `<ListResourceRecordSetsResponse><ResourceRecordSets>`+page+`</ResourceRecordSets>`+more+`</ListResourceRecordSetsResponse>`)
	}))
	t.Cleanup(srv.Close)
	p := newTestRoute53(srv.URL)

	recs, err := p.ListRecords("Z")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, r := range recs {
		ids[r.Content] = r.ID
	}
	if _, err := p.UpdateRecord("Z", ids["192.0.2.1"], Record{Type: "A", Name: "plain.example.com", Content: "192.0.2.2"}); err != nil || posts != 1 {
		t.Fatalf("control: %v, %d changes", err, posts)
	}
	t.Log("CONTROL OK: a simple record is changed")
	if len(recs) != 3 {
		t.Errorf("EXPECTED: 3 records ACTUAL: %d %+v\nPROBLEM CONFIRMED", len(recs), recs)
	}
	for _, ip := range []string{"192.0.2.10", "192.0.2.11"} {
		posts = 0
		_, err := p.UpdateRecord("Z", ids[ip], Record{Type: "A", Name: "w.example.com", Content: "192.0.2.9"})
		if err == nil || !strings.Contains(err.Error(), "routing policy") || posts != 0 {
			t.Errorf("EXPECTED: update of %s refused with the reason, nothing sent ACTUAL: %v, %d sent\nPROBLEM CONFIRMED", ip, err, posts)
		}
		posts = 0
		if err := p.DeleteRecord("Z", ids[ip]); err == nil || !strings.Contains(err.Error(), "routing policy") || posts != 0 {
			t.Errorf("EXPECTED: delete of %s refused with the reason, nothing sent ACTUAL: %v, %d sent\nPROBLEM CONFIRMED", ip, err, posts)
		}
	}
	posts = 0
	if _, err := p.UpdateRecord("Z", ids["192.0.2.1"], Record{Type: "A", Name: "w.example.com", Content: "192.0.2.1"}); err == nil || posts != 0 {
		t.Errorf("moving a record into the group: %v, %d sent", err, posts)
	}
}
