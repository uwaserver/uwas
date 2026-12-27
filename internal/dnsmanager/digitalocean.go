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
	"time"
)

// DigitalOceanProvider implements DNS management via DigitalOcean API.
type DigitalOceanProvider struct {
	apiToken string
	client   *http.Client
	baseURL  string
}

const doBaseURL = "https://api.digitalocean.com/v2"

func NewDigitalOcean(apiToken string) *DigitalOceanProvider {
	return &DigitalOceanProvider{
		apiToken: apiToken,
		client:   &http.Client{Timeout: 30 * time.Second},
		baseURL:  doBaseURL,
	}
}

func (p *DigitalOceanProvider) doRequest(method, path string, body interface{}) ([]byte, error) {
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
	req.Header.Set("Authorization", "Bearer "+p.apiToken)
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
		return nil, fmt.Errorf("digitalocean: read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("DigitalOcean %s %s: %d — %s", method, path, resp.StatusCode, string(data))
	}
	return data, nil
}

func (p *DigitalOceanProvider) ListZones() ([]Zone, error) {
	var zones []Zone
	// DigitalOcean paginates (20 per page by default); follow links.pages.next
	// until it is empty, otherwise only the first page of domains was returned.
	for page := 1; page <= 1000; page++ { // hard cap: runaway guard
		data, err := p.doRequest("GET", fmt.Sprintf("/domains?per_page=200&page=%d", page), nil)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Domains []struct {
				Name string `json:"name"`
			} `json:"domains"`
			Links struct {
				Pages struct {
					Next string `json:"next"`
				} `json:"pages"`
			} `json:"links"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, err
		}
		for _, d := range resp.Domains {
			zones = append(zones, Zone{ID: d.Name, Name: d.Name, Status: "active"})
		}
		if resp.Links.Pages.Next == "" || len(resp.Domains) == 0 {
			return zones, nil
		}
	}
	return nil, fmt.Errorf("digitalocean: zone pagination exceeds 1000 pages")
}

func (p *DigitalOceanProvider) FindZoneByDomain(domain string) (*Zone, error) {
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

func (p *DigitalOceanProvider) ListRecords(zoneID string) ([]Record, error) {
	var records []Record
	// Follow links.pages.next so domains with more than one page of records
	// (20 per page by default) are fully enumerated.
	for page := 1; page <= 1000; page++ { // hard cap: runaway guard
		data, err := p.doRequest("GET", fmt.Sprintf("/domains/%s/records?per_page=200&page=%d", url.PathEscape(zoneID), page), nil)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Records []struct {
				ID       int    `json:"id"`
				Type     string `json:"type"`
				Name     string `json:"name"`
				Data     string `json:"data"`
				TTL      int    `json:"ttl"`
				Priority int    `json:"priority"`
				Port     int    `json:"port"`
				Weight   int    `json:"weight"`
				Flags    int    `json:"flags"`
				Tag      string `json:"tag"`
			} `json:"domain_records"`
			Links struct {
				Pages struct {
					Next string `json:"next"`
				} `json:"pages"`
			} `json:"links"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, err
		}
		for _, r := range resp.Records {
			// The one-line form the panel shows and doRecordBody reads back.
			switch r.Type {
			case "SRV":
				r.Data = fmt.Sprintf("%d %d %s", r.Weight, r.Port, r.Data)
			case "CAA":
				r.Data = fmt.Sprintf(`%d %s "%s"`, r.Flags, r.Tag, r.Data)
			}
			records = append(records, Record{
				ID: fmt.Sprintf("%d", r.ID), Type: r.Type,
				Name: r.Name, Content: r.Data, TTL: r.TTL, Priority: r.Priority,
			})
		}
		if resp.Links.Pages.Next == "" || len(resp.Records) == 0 {
			return records, nil
		}
	}
	return nil, fmt.Errorf("digitalocean: record pagination exceeds 1000 pages")
}

func (p *DigitalOceanProvider) CreateRecord(zoneID string, rec Record) (*Record, error) {
	body := doRecordBody(zoneID, rec)
	data, err := p.doRequest("POST", "/domains/"+url.PathEscape(zoneID)+"/records", body)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Record struct {
			ID int `json:"id"`
		} `json:"domain_record"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("digitalocean: parse create record response: %w", err)
	}
	rec.ID = fmt.Sprintf("%d", resp.Record.ID)
	return &rec, nil
}

func (p *DigitalOceanProvider) UpdateRecord(zoneID, recordID string, rec Record) (*Record, error) {
	body := doRecordBody(zoneID, rec)
	_, err := p.doRequest("PUT", "/domains/"+url.PathEscape(zoneID)+"/records/"+url.PathEscape(recordID), body)
	if err != nil {
		return nil, err
	}
	rec.ID = recordID
	return &rec, nil
}

// doRecordBody is the request body for a record write. DigitalOcean takes the
// port and weight of an SRV record and the flags and tag of a CAA record as
// fields of their own, with only the host in "data" (F73061).
func doRecordBody(zoneID string, rec Record) map[string]interface{} {
	body := map[string]interface{}{
		"type": rec.Type, "name": zoneRelativeName(rec.Name, zoneID), "data": doRecordData(rec),
		"priority": rec.Priority,
	}
	setTTL(body, rec.TTL)
	switch strings.ToUpper(rec.Type) {
	case "SRV":
		if d, ok := parseSRV(rec); ok {
			body["priority"], body["weight"], body["port"], body["data"] = d.Priority, d.Weight, d.Port, dottedHost(d.Target)
		}
	case "CAA":
		if d, ok := parseCAA(rec.Content); ok {
			body["flags"], body["tag"], body["data"] = d.Flags, d.Tag, d.Value
			if !strings.EqualFold(d.Tag, "iodef") && !strings.Contains(d.Value, ";") {
				body["data"] = dottedHost(d.Value)
			}
		}
	}
	return body
}

// doRecordData is the record value as DigitalOcean accepts it. It refuses a
// host name without a trailing dot, the form its own record list and the other
// providers use, so CNAME, MX and NS records could not be saved (F72990). A
// single label such as "@" is left to the API.
func doRecordData(rec Record) string {
	switch strings.ToUpper(rec.Type) {
	case "CNAME", "MX", "NS":
		return dottedHost(rec.Content)
	}
	return rec.Content
}

func dottedHost(host string) string {
	if v := strings.TrimSpace(host); strings.Contains(v, ".") && !strings.HasSuffix(v, ".") {
		return v + "."
	}
	return host
}

func (p *DigitalOceanProvider) DeleteRecord(zoneID, recordID string) error {
	_, err := p.doRequest("DELETE", "/domains/"+url.PathEscape(zoneID)+"/records/"+url.PathEscape(recordID), nil)
	return err
}
