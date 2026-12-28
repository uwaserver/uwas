package uwastls

import (
	"errors"
	"testing"

	"github.com/uwaserver/uwas/internal/dnsmanager"
)

// quotingTXTProvider stores TXT content in double quotes, as Cloudflare does
// with content sent without them ("Cloudflare will automatically add double
// quotes"), and refuses a second identical record.
type quotingTXTProvider struct{ *uniqueIDProvider }

func (q *quotingTXTProvider) CreateRecord(zoneID string, rec dnsmanager.Record) (*dnsmanager.Record, error) {
	rec.Content = `"` + rec.Content + `"`
	for _, r := range q.records[zoneID] {
		if r.Name == rec.Name && r.Content == rec.Content {
			return nil, errors.New("cloudflare: An identical record already exists.")
		}
	}
	return q.uniqueIDProvider.CreateRecord(zoneID, rec)
}

// F73484: the challenge record was looked for without the quotes, so it was
// never removed: each wildcard certificate order left one more in the zone.
func TestDNSChallengeQuotedTXTIsRemoved(t *testing.T) {
	mp := &uniqueIDProvider{mockDNSProvider: &mockDNSProvider{
		zones:   []dnsmanager.Zone{{ID: "z1", Name: "example.com"}},
		records: make(mockZoneRecords),
	}}
	const d = "_acme-challenge.example.com"
	plain := &acmeDNSProvider{dp: mp}
	_ = plain.PresentDNSChallenge(d, "t", "ka")
	if err := plain.CleanupDNSChallenge(d, "t", "ka"); err != nil || len(mp.records["z1"]) != 0 {
		t.Fatalf("control: %v %+v", err, mp.records["z1"])
	}
	t.Log("CONTROL OK: a provider that keeps the text as sent")

	p := &acmeDNSProvider{dp: &quotingTXTProvider{mp}}
	if err := p.PresentDNSChallenge(d, "t", "other"); err != nil {
		t.Fatal(err)
	}
	if err := p.PresentDNSChallenge(d, "t", "ka"); err != nil {
		t.Fatal(err)
	}
	if err := p.PresentDNSChallenge(d, "t", "ka"); err != nil {
		t.Errorf("EXPECTED: a retry uses the record already there ACTUAL: %v\nPROBLEM CONFIRMED", err)
	}
	if err := p.CleanupDNSChallenge(d, "t", "ka"); err != nil {
		t.Fatal(err)
	}
	left := mp.records["z1"]
	if len(left) != 1 || left[0].Content != `"`+dnsChallengeTXT("other")+`"` {
		t.Fatalf("EXPECTED: only the other challenge's record is left ACTUAL: %+v\nPROBLEM CONFIRMED", left)
	}
}
