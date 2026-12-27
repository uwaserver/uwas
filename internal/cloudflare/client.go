// Package cloudflare wraps the Cloudflare Tunnel API and the local cloudflared binary.
// Used by the admin server to create/run real tunnels via the dashboard.
package cloudflare

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const apiBase = "https://api.cloudflare.com/client/v4"

// Client is a thin Cloudflare API wrapper scoped to one account/token.
type Client struct {
	token     string
	accountID string
	http      *http.Client
	baseURL   string
}

// New returns a Client. accountID is the Cloudflare account UUID.
func New(token, accountID string) *Client {
	return &Client{
		token:     token,
		accountID: accountID,
		http:      &http.Client{Timeout: 20 * time.Second},
		baseURL:   apiBase,
	}
}

// envelope is the standard {success,result,errors} CF API envelope.
type envelope struct {
	Success bool            `json:"success"`
	Result  json.RawMessage `json:"result"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

// ErrNotFound is wrapped by the error for an object Cloudflare does not have.
var ErrNotFound = errors.New("not found")

// apiError keeps Cloudflare's message as the text and lets callers test for
// ErrNotFound.
type apiError struct {
	msg      string
	notFound bool
}

func (e *apiError) Error() string        { return "cloudflare: " + e.msg }
func (e *apiError) Is(target error) bool { return target == ErrNotFound && e.notFound }

// do sends a JSON request and returns the unwrapped result. Caller may pass nil body.
func (c *Client) do(method, path string, body any) (json.RawMessage, error) {
	var rdr io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal body: %w", err)
		}
		rdr = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, c.baseURL+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("parse response (status %d): %w", resp.StatusCode, err)
	}
	if !env.Success {
		if len(env.Errors) > 0 {
			// 7000 and 7003 also come with a 404, but mean a bad path, such as a
			// wrong account ID, not a missing object.
			code := env.Errors[0].Code
			return nil, &apiError{
				msg:      env.Errors[0].Message,
				notFound: resp.StatusCode == http.StatusNotFound && code != 7000 && code != 7003,
			}
		}
		return nil, fmt.Errorf("cloudflare: request failed (status %d)", resp.StatusCode)
	}
	return env.Result, nil
}

// doListPages issues paginated GETs against a Cloudflare list endpoint,
// following result_info.total_pages until every page is collected. It returns
// the raw `result` array from each page so callers keep control of decoding
// (and its error message). pathBase must not already carry page/per_page.
// Without pagination, list callers saw only the first page (default 50 items),
// so accounts with more zones failed lookups for anything past page 1.
func (c *Client) doListPages(pathBase string) ([]json.RawMessage, error) {
	sep := "?"
	if strings.Contains(pathBase, "?") {
		sep = "&"
	}
	var pages []json.RawMessage
	// Fetch the first page to discover totalPages; no runaway cap needed since
	// the API itself tells us when to stop.
	path := fmt.Sprintf("%s%sper_page=50&page=1", pathBase, sep)
	req, err := http.NewRequest("GET", c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	// Close as soon as this page is read — see the note in the loop below.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	var firstEnv struct {
		envelope
		ResultInfo struct {
			TotalPages int `json:"total_pages"`
		} `json:"result_info"`
	}
	if err := json.Unmarshal(raw, &firstEnv); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	if !firstEnv.Success {
		if len(firstEnv.Errors) > 0 {
			return nil, fmt.Errorf("cloudflare: %s", firstEnv.Errors[0].Message)
		}
		return nil, fmt.Errorf("cloudflare: request failed")
	}
	totalPages := firstEnv.ResultInfo.TotalPages
	if totalPages <= 0 {
		totalPages = 1
	}
	pages = append(pages, firstEnv.Result)
	if totalPages <= 1 {
		return pages, nil
	}
	for page := 2; page <= totalPages; page++ {
		path := fmt.Sprintf("%s%sper_page=50&page=%d", pathBase, sep, page)
		req, err := http.NewRequest("GET", c.baseURL+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		// Read this page's body and close it before requesting the next one.
		// A `defer` here would run at function return, not at the end of the
		// iteration, so every page's body and pooled connection would stay
		// open for the whole pagination walk — exactly the many-page case
		// this function exists to handle.
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read response: %w", err)
		}
		var env struct {
			envelope
			ResultInfo struct {
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, fmt.Errorf("parse response: %w", err)
		}
		if !env.Success {
			if len(env.Errors) > 0 {
				return nil, fmt.Errorf("cloudflare: %s", env.Errors[0].Message)
			}
			return nil, fmt.Errorf("cloudflare: request failed")
		}
		pages = append(pages, env.Result)
	}
	return pages, nil
}

// --- Tunnel operations ---

// Tunnel mirrors the Cloudflare Tunnel API resource (cfd_tunnel).
type Tunnel struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"created_at"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	Status    string     `json:"status,omitempty"`
}

// CreateTunnel creates a locally-managed tunnel and returns its UUID + name.
// configSrc must be "cloudflare" (we manage ingress via API).
func (c *Client) CreateTunnel(name string) (*Tunnel, error) {
	secret, err := randomTunnelSecret()
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"name":          name,
		"config_src":    "cloudflare",
		"tunnel_secret": secret,
	}
	raw, err := c.do("POST", "/accounts/"+url.PathEscape(c.accountID)+"/cfd_tunnel", body)
	if err != nil {
		return nil, err
	}
	var t Tunnel
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, fmt.Errorf("parse tunnel: %w", err)
	}
	return &t, nil
}

// DeleteTunnel removes a tunnel. Will fail if the tunnel still has active connections.
func (c *Client) DeleteTunnel(tunnelID string) error {
	_, err := c.do("DELETE", "/accounts/"+url.PathEscape(c.accountID)+"/cfd_tunnel/"+url.PathEscape(tunnelID), nil)
	return err
}

// GetTunnelToken returns the connector token used by `cloudflared tunnel run --token <T>`.
// Returned as a base64-encoded JWT-like string.
func (c *Client) GetTunnelToken(tunnelID string) (string, error) {
	raw, err := c.do("GET", "/accounts/"+url.PathEscape(c.accountID)+"/cfd_tunnel/"+url.PathEscape(tunnelID)+"/token", nil)
	if err != nil {
		return "", err
	}
	// API returns the token as a bare JSON string.
	var token string
	if err := json.Unmarshal(raw, &token); err != nil {
		return "", fmt.Errorf("parse token: %w", err)
	}
	return token, nil
}

// IngressRule maps a public hostname to a local target service.
type IngressRule struct {
	Hostname string `json:"hostname,omitempty"`
	Path     string `json:"path,omitempty"`
	Service  string `json:"service"` // e.g. "http://localhost:8080" or "http_status:404"
}

// PutTunnelConfig writes the ingress configuration for a tunnel. The last rule
// must have no hostname and a fallback service like "http_status:404".
func (c *Client) PutTunnelConfig(tunnelID string, rules []IngressRule) error {
	body := map[string]any{
		"config": map[string]any{
			"ingress": rules,
		},
	}
	_, err := c.do("PUT", "/accounts/"+url.PathEscape(c.accountID)+"/cfd_tunnel/"+url.PathEscape(tunnelID)+"/configurations", body)
	return err
}

// --- DNS operations (for tunnel hostname CNAMEs) ---

// Zone is the minimal zone shape we need.
type Zone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FindZoneByHostname returns the zone whose name is the longest suffix of host.
// E.g. host="api.app.example.com" with zones {example.com, app.example.com}
// returns app.example.com.
func (c *Client) FindZoneByHostname(host string) (*Zone, error) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	pages, err := c.doListPages("/zones")
	if err != nil {
		return nil, err
	}
	var best *Zone
	for _, raw := range pages {
		var zones []Zone
		if err := json.Unmarshal(raw, &zones); err != nil {
			return nil, fmt.Errorf("parse zones: %w", err)
		}
		for i := range zones {
			zn := strings.ToLower(zones[i].Name)
			if host == zn || strings.HasSuffix(host, "."+zn) {
				if best == nil || len(zn) > len(best.Name) {
					z := zones[i]
					best = &z
				}
			}
		}
	}
	if best == nil {
		return nil, fmt.Errorf("no zone covers hostname %q", host)
	}
	return best, nil
}

// DNSRecord is the minimal record shape we read back.
type DNSRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

// CreateTunnelCNAME creates a proxied CNAME hostname → {tunnelID}.cfargotunnel.com.
// Returns the new record ID.
func (c *Client) CreateTunnelCNAME(zoneID, hostname, tunnelID string) (string, error) {
	body := map[string]any{
		"type":    "CNAME",
		"name":    hostname,
		"content": tunnelID + ".cfargotunnel.com",
		"ttl":     1, // automatic
		"proxied": true,
		"comment": "Managed by UWAS — cloudflare tunnel",
	}
	raw, err := c.do("POST", "/zones/"+url.PathEscape(zoneID)+"/dns_records", body)
	if err != nil {
		return "", err
	}
	var rec DNSRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return "", fmt.Errorf("parse record: %w", err)
	}
	return rec.ID, nil
}

// DeleteDNSRecord removes a DNS record from a zone.
func (c *Client) DeleteDNSRecord(zoneID, recordID string) error {
	_, err := c.do("DELETE", "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(recordID), nil)
	return err
}
