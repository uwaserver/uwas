package dnsmanager

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// HetznerProvider implements DNS management via Hetzner DNS API.
type HetznerProvider struct {
	apiToken string
	client   *http.Client
	baseURL  string
	// zoneNames maps zone id to zone name, filled by ListZones.
	zoneNames sync.Map
}

const hetznerBaseURL = "https://dns.hetzner.com/api/v1"

func NewHetzner(apiToken string) *HetznerProvider {
	return &HetznerProvider{
		apiToken: apiToken,
		client:   &http.Client{Timeout: 30 * time.Second},
		baseURL:  hetznerBaseURL,
	}
}

func (p *HetznerProvider) hetznerRequest(method, path string, body interface{}) ([]byte, error) {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, p.baseURL+path, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Auth-API-Token", p.apiToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return nil, fmt.Errorf("hetzner: read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("hetzner %s %s: %d - %s", method, path, resp.StatusCode, string(data))
	}
	return data, nil
}

func (p *HetznerProvider) ListZones() ([]Zone, error) {
	var zones []Zone
	// Follow meta.pagination.last_page; without this only the first 100 zones
	// (Hetzner's default page size) were returned.
	for page := 1; page <= 1000; page++ { // hard cap: runaway guard
		data, err := p.hetznerRequest("GET", fmt.Sprintf("/zones?per_page=100&page=%d", page), nil)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Zones []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"zones"`
			Meta struct {
				Pagination struct {
					LastPage int `json:"last_page"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, err
		}
		for _, z := range resp.Zones {
			zones = append(zones, Zone{ID: z.ID, Name: z.Name, Status: "active"})
			p.zoneNames.Store(z.ID, z.Name)
		}
		if len(resp.Zones) == 0 || resp.Meta.Pagination.LastPage <= page {
			return zones, nil
		}
	}
	return nil, fmt.Errorf("hetzner: zone pagination exceeds 1000 pages")
}

func (p *HetznerProvider) FindZoneByDomain(domain string) (*Zone, error) {
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	zones, err := p.ListZones()
	if err != nil {
		return nil, err
	}
	// Match the most-specific zone first. Taking the first match in API order
	// returned the parent when an account holds both a zone and a nested zone:
	// "sub.foo.example.com" ends with ".example.com", so an earlier
	// "example.com" won over "foo.example.com". The ACME DNS-01 challenge TXT
	// record is then created in the wrong zone and the CA never sees it. Sort
	// longest-name-first, the same rule Route53 and Cloudflare already apply.
	sort.Slice(zones, func(i, j int) bool {
		return len(zones[i].Name) > len(zones[j].Name)
	})
	for _, z := range zones {
		name := strings.ToLower(strings.TrimSuffix(z.Name, "."))
		if name == domain || strings.HasSuffix(domain, "."+name) {
			return &z, nil
		}
	}
	return nil, fmt.Errorf("zone not found for domain %s", domain)
}

func (p *HetznerProvider) ListRecords(zoneID string) ([]Record, error) {
	var records []Record
	// Follow meta.pagination.last_page so zones with more than one page of
	// records (100 per page) are fully enumerated.
	for page := 1; page <= 1000; page++ { // hard cap: runaway guard
		data, err := p.hetznerRequest("GET", fmt.Sprintf("/records?zone_id=%s&per_page=100&page=%d", url.QueryEscape(zoneID), page), nil)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Records []struct {
				ID    string `json:"id"`
				Type  string `json:"type"`
				Name  string `json:"name"`
				Value string `json:"value"`
				TTL   int    `json:"ttl"`
			} `json:"records"`
			Meta struct {
				Pagination struct {
					LastPage int `json:"last_page"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, err
		}
		for _, r := range resp.Records {
			records = append(records, Record{ID: r.ID, Type: r.Type, Name: r.Name, Content: r.Value, TTL: r.TTL})
		}
		if len(resp.Records) == 0 || resp.Meta.Pagination.LastPage <= page {
			return records, nil
		}
	}
	return nil, fmt.Errorf("hetzner: record pagination exceeds 1000 pages")
}

func (p *HetznerProvider) CreateRecord(zoneID string, rec Record) (*Record, error) {
	body := map[string]interface{}{
		"zone_id": zoneID, "type": rec.Type, "name": p.recordName(zoneID, rec.Name),
		"value": mxValue(rec),
	}
	setTTL(body, rec.TTL)
	data, err := p.hetznerRequest("POST", "/records", body)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Record struct {
			ID string `json:"id"`
		} `json:"record"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("hetzner: parse create record response: %w", err)
	}
	rec.ID = resp.Record.ID
	return &rec, nil
}

func (p *HetznerProvider) UpdateRecord(zoneID, recordID string, rec Record) (*Record, error) {
	body := map[string]interface{}{
		"zone_id": zoneID, "type": rec.Type, "name": p.recordName(zoneID, rec.Name),
		"value": mxValue(rec),
	}
	setTTL(body, rec.TTL)
	_, err := p.hetznerRequest("PUT", "/records/"+url.PathEscape(recordID), body)
	if err != nil {
		return nil, err
	}
	rec.ID = recordID
	return &rec, nil
}

func (p *HetznerProvider) DeleteRecord(zoneID, recordID string) error {
	_, err := p.hetznerRequest("DELETE", "/records/"+url.PathEscape(recordID), nil)
	return err
}

// recordName is name as Hetzner stores it, relative to the zone. The zone name
// is the one ListZones saw for this id (every caller resolves the zone first);
// for an id never listed the name is sent as given.
// recordName converts a full domain name to a Hetzner zone-relative name
// when the zone name is known from an earlier ListZones call; for an id
// never listed the name is sent as given.
func (p *HetznerProvider) recordName(zoneID, name string) string {
	zone, _ := p.zoneNames.Load(zoneID)
	z, _ := zone.(string)
	return zoneRelativeName(name, z)
}
