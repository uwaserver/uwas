package admin

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/uwaserver/uwas/internal/dnsmanager"
)

// F73255: sync looked at the first A record only. With a second one that points
// elsewhere it answered "synced" while part of the visitors still went there,
// and with this server's address in the second record it rewrote the first to
// the same address, which providers refuse as a duplicate.
func TestDNSSyncWithSeveralARecords(t *testing.T) {
	const ip, oldIP = "203.0.113.10", "198.51.100.9"
	for _, c := range []struct {
		name       string
		have, want []string
		wantOthers []string
	}{
		{"control: one stale record", []string{oldIP}, []string{ip}, nil},
		{"stale second record", []string{ip, oldIP}, []string{ip, oldIP}, []string{oldIP}},
		{"stale first record", []string{oldIP, ip}, []string{oldIP, ip}, []string{oldIP}},
		{"two stale records", []string{oldIP, "198.51.100.8"}, []string{ip, "198.51.100.8"}, []string{"198.51.100.8"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newStubProvider()
			p.addZone("z1", "example.com")
			for _, v := range c.have {
				p.CreateRecord("z1", dnsmanager.Record{Type: "A", Name: "example.com", Content: v, TTL: 300})
			}
			rec := syncDomain(t, p, "example.com")
			var body struct {
				Others []string `json:"other_records"`
			}
			json.Unmarshal(rec.Body.Bytes(), &body)
			if got := contentOf(t, p, "example.com"); rec.Code != 200 || !slices.Equal(got, c.want) || !slices.Equal(body.Others, c.wantOthers) {
				t.Errorf("EXPECTED: records %v, reported %v\nACTUAL: %d records %v, reported %v\nPROBLEM CONFIRMED", c.want, c.wantOthers, rec.Code, got, body.Others)
			}
		})
	}
}
