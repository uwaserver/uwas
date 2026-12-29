package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/domainutil"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/metrics"
)

// Server implements the Model Context Protocol (MCP) for AI-driven management.
type Server struct {
	config  *config.Config
	logger  *logger.Logger
	metrics *metrics.Collector
	cache   *cache.Engine
	tools   map[string]Tool
}

// SetCache sets the cache engine for purge operations.
func (s *Server) SetCache(c *cache.Engine) { s.cache = c }

// Tool is an MCP tool that can be invoked.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Handler     func(input json.RawMessage) (any, error)
}

type ToolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

func New(cfg *config.Config, log *logger.Logger, m *metrics.Collector) *Server {
	s := &Server{
		config:  cfg,
		logger:  log,
		metrics: m,
		tools:   make(map[string]Tool),
	}
	s.registerTools()
	return s
}

func (s *Server) registerTools() {
	s.tools["domain_list"] = Tool{
		Name:        "domain_list",
		Description: "List all configured domains with their type and SSL mode",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			type info struct {
				Host string `json:"host"`
				Type string `json:"type"`
				SSL  string `json:"ssl"`
			}
			domains := []info{}
			for _, d := range s.config.Domains {
				domains = append(domains, info{Host: d.Host, Type: d.Type, SSL: d.SSL.Mode})
			}
			return domains, nil
		},
	}

	s.tools["stats"] = Tool{
		Name:        "stats",
		Description: "Get server statistics including requests, cache, and connections",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			return map[string]any{
				"requests_total": s.metrics.RequestsTotal.Load(),
				"cache_hits":     s.metrics.CacheHits.Load(),
				"cache_misses":   s.metrics.CacheMisses.Load(),
				"active_conns":   s.metrics.ActiveConns.Load(),
				"bytes_sent":     s.metrics.BytesSent.Load(),
			}, nil
		},
	}

	s.tools["config_show"] = Tool{
		Name:        "config_show",
		Description: "Show current server configuration (sanitized, no secrets)",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			return map[string]any{
				"global": map[string]any{
					"worker_count":    s.config.Global.WorkerCount,
					"max_connections": s.config.Global.MaxConnections,
					"log_level":       s.config.Global.LogLevel,
				},
				"domain_count": len(s.config.Domains),
			}, nil
		},
	}

	s.tools["cache_purge"] = Tool{
		Name:        "cache_purge",
		Description: "Purge cache entries by tag or purge all",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"tag":{"type":"string","description":"Tag to purge (empty = purge all)"}}}`),
		Handler: func(input json.RawMessage) (any, error) {
			var params struct {
				Tag json.RawMessage `json:"tag"`
			}
			// Reject malformed input rather than falling through to PurgeAll:
			// a JSON error would otherwise leave Tag empty and wipe the whole
			// cache on an unintended/garbled request. A null input or a
			// misspelled key ({"tags":...}) is garbled too — Unmarshal accepts
			// both silently — so only an explicit {} / empty tag purges all.
			if bytes.Equal(bytes.TrimSpace(input), []byte("null")) {
				return nil, fmt.Errorf("invalid cache_purge input: null")
			}
			dec := json.NewDecoder(bytes.NewReader(input))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&params); err != nil {
				return nil, fmt.Errorf("invalid cache_purge input: %w", err)
			}
			if _, err := dec.Token(); err != io.EOF {
				return nil, fmt.Errorf("invalid cache_purge input: trailing data")
			}
			// {"tag":null} would silently become "" and purge everything.
			tag := ""
			if params.Tag != nil {
				if err := json.Unmarshal(params.Tag, &tag); err != nil || bytes.Equal(params.Tag, []byte("null")) {
					return nil, fmt.Errorf("invalid cache_purge input: tag must be a string")
				}
			}
			if s.cache == nil {
				return map[string]string{"status": "cache not enabled"}, nil
			}
			if tag != "" {
				count, err := s.cache.PurgeTags(tag)
				if err != nil {
					// Entries Redis still holds go on being served (F73713).
					return nil, fmt.Errorf("cache not fully purged: %w", err)
				}
				return map[string]any{"status": "purged", "tag": tag, "count": count}, nil
			}
			if err := s.cache.PurgeAll(); err != nil {
				return nil, fmt.Errorf("cache not fully purged: %w", err)
			}
			return map[string]string{"status": "all purged"}, nil
		},
	}

	s.tools["domain_get"] = Tool{
		Name:        "domain_get",
		Description: "Get detailed configuration for a specific domain (secrets redacted)",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"host":{"type":"string","description":"Domain hostname"}},"required":["host"]}`),
		Handler: func(input json.RawMessage) (any, error) {
			var params struct {
				Host string `json:"host"`
			}
			if err := json.Unmarshal(input, &params); err != nil {
				return nil, fmt.Errorf("invalid input: %w", err)
			}
			// Same lookup as the admin API's domain detail: case, a trailing
			// dot and the www. spelling all name the configured domain, and the
			// site wins over a legacy "www." redirect record listed first (F72849).
			want := domainutil.CanonicalDomainHostname(params.Host)
			found := -1
			for i, d := range s.config.Domains {
				if domainutil.CanonicalDomainHostname(d.Host) != want {
					continue
				}
				if domainutil.NormalizeDomainHostname(d.Host) == want {
					found = i
					break
				}
				if found < 0 {
					found = i
				}
			}
			if found >= 0 {
				return sanitizeDomainForMCP(s.config.Domains[found]), nil
			}
			return nil, fmt.Errorf("domain not found: %s", params.Host)
		},
	}

	s.tools["domain_types"] = Tool{
		Name:        "domain_types",
		Description: "Count domains by type (static, php, proxy, app, redirect)",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			counts := map[string]int{}
			for _, d := range s.config.Domains {
				counts[d.Type]++
			}
			counts["total"] = len(s.config.Domains)
			return counts, nil
		},
	}

	s.tools["ssl_status"] = Tool{
		Name:        "ssl_status",
		Description: "Show SSL/TLS configuration status for all domains",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			type info struct {
				Host    string `json:"host"`
				SSLMode string `json:"ssl_mode"`
			}
			result := []info{}
			for _, d := range s.config.Domains {
				result = append(result, info{Host: d.Host, SSLMode: d.SSL.Mode})
			}
			return result, nil
		},
	}

	s.tools["security_overview"] = Tool{
		Name:        "security_overview",
		Description: "Show security configuration overview: WAF, rate limiting, IP ACLs across all domains",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			type domSec struct {
				Host      string `json:"host"`
				WAF       bool   `json:"waf"`
				RateLimit int    `json:"rate_limit_rps"`
				IPWhite   int    `json:"ip_whitelist_count"`
				IPBlack   int    `json:"ip_blacklist_count"`
			}
			result := []domSec{}
			for _, d := range s.config.Domains {
				ds := domSec{
					Host:      d.Host,
					WAF:       d.Security.WAF.Enabled,
					RateLimit: d.Security.RateLimit.Requests,
					IPWhite:   len(d.Security.IPWhitelist),
					IPBlack:   len(d.Security.IPBlacklist),
				}
				result = append(result, ds)
			}
			return result, nil
		},
	}

	s.tools["cache_stats"] = Tool{
		Name:        "cache_stats",
		Description: "Get cache hit/miss statistics and memory usage",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			hits := s.metrics.CacheHits.Load()
			misses := s.metrics.CacheMisses.Load()
			total := hits + misses
			hitRate := float64(0)
			if total > 0 {
				hitRate = float64(hits) / float64(total) * 100
			}
			stats := map[string]any{
				"hits":     hits,
				"misses":   misses,
				"total":    total,
				"hit_rate": fmt.Sprintf("%.1f%%", hitRate),
			}
			// The memory usage the description promises (F72851).
			if s.cache != nil {
				cs := s.cache.Stats()
				stats["memory_used_bytes"] = cs["used_bytes"]
				stats["memory_entries"] = cs["entries"]
			}
			return stats, nil
		},
	}

	s.tools["error_summary"] = Tool{
		Name:        "error_summary",
		Description: "Get request error rate summary by status code class",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			return map[string]any{
				"requests_total": s.metrics.RequestsTotal.Load(),
				"status_1xx":     s.metrics.RequestsByCode[0].Load(),
				"status_2xx":     s.metrics.RequestsByCode[1].Load(),
				"status_3xx":     s.metrics.RequestsByCode[2].Load(),
				"status_4xx":     s.metrics.RequestsByCode[3].Load(),
				"status_5xx":     s.metrics.RequestsByCode[4].Load(),
				"bytes_sent":     s.metrics.BytesSent.Load(),
				"active_conns":   s.metrics.ActiveConns.Load(),
			}, nil
		},
	}

	s.tools["config_summary"] = Tool{
		Name:        "config_summary",
		Description: "Show server configuration summary: listeners, features enabled, domain count",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			return map[string]any{
				"http_listen":     s.config.Global.HTTPListen,
				"https_listen":    s.config.Global.HTTPSListen,
				"http3":           s.config.Global.HTTP3Enabled,
				"admin_enabled":   s.config.Global.Admin.Enabled,
				"cache_enabled":   s.config.Global.Cache.Enabled,
				"backup_enabled":  s.config.Global.Backup.Enabled,
				"max_connections": s.config.Global.MaxConnections,
				"domain_count":    len(s.config.Domains),
				"log_level":       s.config.Global.LogLevel,
			}, nil
		},
	}

	s.tools["performance"] = Tool{
		Name:        "performance",
		Description: "Get performance metrics: request rate, latency percentiles, throughput",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(_ json.RawMessage) (any, error) {
			// Rate and throughput are averages since start; latencies cover the
			// recent requests and are named as in the admin API (F72851).
			requests, bytesSent := s.metrics.RequestsTotal.Load(), s.metrics.BytesSent.Load()
			uptime := max(time.Since(s.metrics.StartTime).Seconds(), 1)
			p50, p95, p99, slowest := s.metrics.Percentiles()
			return map[string]any{
				"requests_per_second": float64(requests) / uptime,
				"bytes_per_second":    float64(bytesSent) / uptime,
				"latency_p50_ms":      p50 * 1000,
				"latency_p95_ms":      p95 * 1000,
				"latency_p99_ms":      p99 * 1000,
				"latency_max_ms":      slowest * 1000,

				"requests_total":  requests,
				"active_conns":    s.metrics.ActiveConns.Load(),
				"bytes_sent":      bytesSent,
				"cache_hits":      s.metrics.CacheHits.Load(),
				"cache_misses":    s.metrics.CacheMisses.Load(),
				"slow_requests":   s.metrics.SlowRequests.Load(),
				"static_requests": s.metrics.StaticRequests.Load(),
				"php_requests":    s.metrics.PHPRequests.Load(),
				"proxy_requests":  s.metrics.ProxyRequests.Load(),
			}, nil
		},
	}
}

// ListTools returns all available tools, ordered by name. The tool map has no
// order of its own, so listing it directly reshuffled tools/list on every call;
// a client that passes the list to a model (prompt caching, reproducible
// sessions) needs it to stay put (F49302).
func (s *Server) ListTools() []ToolInfo {
	var tools []ToolInfo
	for _, t := range s.tools {
		tools = append(tools, ToolInfo{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: bytes.Clone(t.InputSchema),
		})
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	return tools
}

// CallTool invokes a tool by name.
func (s *Server) CallTool(name string, input json.RawMessage) (any, error) {
	tool, ok := s.tools[name]
	if !ok {
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
	return tool.Handler(input)
}

// sanitizeDomainForMCP returns a copy of d with secret-bearing fields
// cleared. Used by domain_get because MCP responses go to AI agents that
// may not be on the same trust boundary as the dashboard. The dashboard
// path (handleDomainDetail) intentionally does NOT sanitize — operators
// need to view and edit these fields there.
func sanitizeDomainForMCP(d config.Domain) config.Domain {
	d.PHP.Env = nil         // env vars frequently hold DB creds, API keys
	d.App.Env = nil         // same for non-PHP apps
	d.BasicAuth.Users = nil // username → password map (often hashed, but still)
	d.Locations = sanitizeLocations(d.Locations)
	d.WebhookSecret = "" // per-domain webhook HMAC
	d.SSL.Key = ""       // path or inline private key — neither belongs in agent output

	// php.ini overrides can carry credentials too (mysqli.default_pw).
	d.PHP.ConfigOverrides = sanitizePHPOverrides(d.PHP.ConfigOverrides)

	// URL-shaped fields are secret-bearing too: a reverse-proxy upstream,
	// canary, mirror or redirect target routinely carries HTTP basic-auth
	// userinfo in its authority. Strip the credential but keep scheme, host
	// and path — the agent still needs to know where the traffic goes.
	d.Proxy.Upstreams = sanitizeUpstreams(d.Proxy.Upstreams)
	d.Proxy.Canary.Upstreams = sanitizeUpstreams(d.Proxy.Canary.Upstreams)
	d.Proxy.Mirror.Backend = sanitizeUpstreamAddress(d.Proxy.Mirror.Backend)
	d.Redirect.Target = sanitizeURLUserinfo(d.Redirect.Target)

	// headers.request_add is set on the request before it is proxied, so a
	// credential header there authenticates uwas to the backend exactly like
	// upstream userinfo does. Response headers (add/response_add, location
	// headers) go to every client and are not secret.
	d.Headers.RequestAdd = sanitizeRequestHeaders(d.Headers.RequestAdd)
	return d
}

// redactedValue replaces a secret value while keeping its key visible, so the
// agent can still see that the header is configured.
const redactedValue = "[redacted]"

// sanitizeRequestHeaders returns a copy of h with credential-bearing header
// values redacted. The copy is required: the map aliases the live config.
func sanitizeRequestHeaders(h map[string]string) map[string]string {
	if len(h) == 0 {
		return h
	}
	out := make(map[string]string, len(h))
	for k, v := range h {
		if isCredentialHeader(k) {
			v = redactedValue
		}
		out[k] = v
	}
	return out
}

// isCredentialHeader reports whether a header name carries a credential:
// the standard auth/cookie headers, or a name containing a credential word
// (X-Api-Key, X-Auth-Token, X-Amz-Security-Token, ...).
func isCredentialHeader(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	switch n {
	case "authorization", "proxy-authorization", "cookie":
		return true
	}
	for _, w := range []string{"auth", "token", "secret", "password", "passwd", "api-key", "apikey", "api_key"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

// sanitizePHPOverrides returns a copy of o with credential-bearing php.ini
// values redacted (mysqli.default_pw and the like pass the override
// allowlist). The copy is required: the map aliases the live config.
func sanitizePHPOverrides(o map[string]string) map[string]string {
	if len(o) == 0 {
		return o
	}
	out := make(map[string]string, len(o))
	for k, v := range o {
		if isCredentialINIKey(k) {
			v = redactedValue
		}
		out[k] = v
	}
	return out
}

// isCredentialINIKey reports whether a php.ini directive name carries a
// credential (mysqli.default_pw, mysql.default_password, ...).
func isCredentialINIKey(name string) bool {
	n := strings.ToLower(name)
	for _, w := range []string{"pass", "_pw", ".pw", "secret", "token", "key"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

// sanitizeURLUserinfo removes the userinfo component from a URL, leaving the
// rest intact. A value that does not parse, or that carries no userinfo, is
// returned unchanged — redaction must never mangle ordinary addresses.
func sanitizeURLUserinfo(raw string) string {
	if raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

// sanitizeUpstreamAddress redacts userinfo from a proxy upstream or mirror
// address. These accept the scheme-less "user:pass@host:port" form: config
// validation and the proxy pool both parse NormalizeProxyUpstreamAddress(addr),
// which prefixes http://. Parsed raw, url.Parse reads "user" as the scheme and
// the password as opaque data (u.User == nil), so the credential would pass
// through sanitizeURLUserinfo untouched. Redact the normalized form; an
// address without a credential is still returned exactly as written.
func sanitizeUpstreamAddress(raw string) string {
	norm := config.NormalizeProxyUpstreamAddress(raw)
	if out := sanitizeURLUserinfo(norm); out != norm {
		return out
	}
	return raw
}

// sanitizeLocations clears the per-path basic-auth credentials on each location.
//
// Two things this must get right, and why the copy is not optional:
//   - LocationConfig.BasicAuth is a *BasicAuthConfig (internal/config/domain.go),
//     so it is a POINTER into the caller's live config. Nilling Users through
//     it would strip credentials from the running server, so the struct is
//     copied before being edited.
//   - The Locations slice header aliases the caller's backing array even though
//     config.Domain is passed by value, so the slice is copied first.
//
// Leaving this out leaks per-path HTTP basic-auth credentials to the MCP client:
// ConfigExport treats the identical field as a secret (settings/handler.go
// nils both d.BasicAuth.Users and d.Locations[j].BasicAuth.Users), and
// domain_get is documented "(secrets redacted)" precisely because its response
// goes to an AI agent that may be on a different trust boundary than the
// dashboard. Enabled/Realm are not secrets and are preserved, so the agent can
// still see that a location is protected.
func sanitizeLocations(locs []config.LocationConfig) []config.LocationConfig {
	if len(locs) == 0 {
		return locs
	}
	out := make([]config.LocationConfig, len(locs))
	copy(out, locs)
	for i := range out {
		// Per-location proxy_pass / redirect are URL-shaped like the domain
		// upstreams and redirect target, and carry userinfo the same way.
		out[i].ProxyPass = sanitizeURLUserinfo(out[i].ProxyPass)
		out[i].Redirect = sanitizeURLUserinfo(out[i].Redirect)
		if out[i].BasicAuth == nil {
			continue
		}
		ba := *out[i].BasicAuth
		ba.Users = nil
		out[i].BasicAuth = &ba
	}
	return out
}

// sanitizeUpstreams copies the slice before rewriting each address. The copy
// is required, not stylistic: sanitizeDomainForMCP takes config.Domain by
// value, but a slice header still aliases the caller's backing array, so
// mutating in place would strip credentials from the caller's live config —
// silently breaking the running proxy that needs them to reach its backend.
func sanitizeUpstreams(ups []config.Upstream) []config.Upstream {
	if len(ups) == 0 {
		return ups
	}
	out := make([]config.Upstream, len(ups))
	copy(out, ups)
	for i := range out {
		out[i].Address = sanitizeUpstreamAddress(out[i].Address)
	}
	return out
}
