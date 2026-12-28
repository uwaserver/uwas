package dnsmanager

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F73414: Route 53 alias record sets (AliasTarget, no TTL and no values) were
// left out of the record list, so the panel showed a site behind a load balancer
// as having no address. They are listed, and changing one is refused before
// anything is sent: UWAS cannot write aliases.
func TestRoute53AliasSetsAreListedNotEdited(t *testing.T) {
	var batches []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			batches = append(batches, string(b))
			if strings.Contains(string(b), "<Name>example.com.</Name>") {
				w.WriteHeader(http.StatusBadRequest)
				if strings.Contains(string(b), "DELETE") {
					io.WriteString(w, `<ErrorResponse><Error><Code>InvalidInput</Code></Error></ErrorResponse>`)
				} else {
					io.WriteString(w, `<InvalidChangeBatch><Messages><Message>Tried to create resource record set [name='example.com.', type='A'] but it already exists</Message></Messages></InvalidChangeBatch>`)
				}
			}
			return
		}
		io.WriteString(w, `<ListResourceRecordSetsResponse><ResourceRecordSets>
<ResourceRecordSet><Name>example.com.</Name><Type>A</Type><AliasTarget><HostedZoneId>Z1</HostedZoneId><DNSName>lb-1.eu-west-1.elb.amazonaws.com.</DNSName><EvaluateTargetHealth>false</EvaluateTargetHealth></AliasTarget></ResourceRecordSet>
<ResourceRecordSet><Name>www.example.com.</Name><Type>A</Type><TTL>300</TTL><ResourceRecords><ResourceRecord><Value>192.0.2.1</Value></ResourceRecord></ResourceRecords></ResourceRecordSet>
</ResourceRecordSets><IsTruncated>false</IsTruncated></ListResourceRecordSetsResponse>`)
	}))
	t.Cleanup(srv.Close)
	p := newTestRoute53(srv.URL)

	recs, err := p.ListRecords("Z")
	if err != nil {
		t.Fatal(err)
	}
	var alias, plain *Record
	for i := range recs {
		switch recs[i].Name {
		case "example.com":
			alias = &recs[i]
		case "www.example.com":
			plain = &recs[i]
		}
	}
	if plain == nil || plain.Content != "192.0.2.1" {
		t.Fatalf("control: %+v", recs)
	}
	t.Log("CONTROL OK")
	if alias == nil {
		t.Fatalf("PROBLEM CONFIRMED: EXPECTED the alias of example.com in the list ACTUAL %+v", recs)
	}
	if alias.Type != "A" || alias.Content != "ALIAS lb-1.eu-west-1.elb.amazonaws.com" {
		t.Errorf("alias record: %+v", *alias)
	}

	refused := func(what string, err error, sent int) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "alias") || len(batches) != sent {
			t.Errorf("%s: err %v, %d batches sent, want a refusal naming the alias and %d", what, err, len(batches), sent)
		}
		batches = nil
	}
	_, err = p.UpdateRecord("Z", alias.ID, Record{Type: "A", Name: "example.com", Content: "192.0.2.9"})
	refused("update", err, 0)
	refused("delete", p.DeleteRecord("Z", alias.ID), 0)
	_, err = p.UpdateRecord("Z", plain.ID, Record{Type: "A", Name: "example.com", Content: "192.0.2.1"})
	refused("move onto alias", err, 0)
	_, err = p.CreateRecord("Z", Record{Type: "A", Name: "example.com", Content: "192.0.2.9"})
	refused("create", err, 1) // the CREATE itself, which Route 53 rejects

	if _, err := p.UpdateRecord("Z", plain.ID, Record{Type: "A", Name: "www.example.com", Content: "192.0.2.2"}); err != nil || len(batches) != 1 {
		t.Errorf("ordinary record: %v, %d batches", err, len(batches))
	}
}
