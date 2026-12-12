package admin

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/domainutil"
	"github.com/uwaserver/uwas/internal/preview"
	"github.com/uwaserver/uwas/internal/serverip"
)

// Website preview links (#124): a temporary hostname that serves a domain's
// site before its DNS points here. See internal/preview.

// SetPreviewStore wires the store the HTTP listener serves preview links from.
func (s *Server) SetPreviewStore(p *preview.Store) { s.previews = p }

// previewPublicIP is serverip.PublicIP, replaceable in tests.
var previewPublicIP = serverip.PublicIP

var previewBaseRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

type previewView struct {
	Token     string    `json:"token"`
	Domain    string    `json:"domain"`
	URL       string    `json:"url"`
	CreatedBy string    `json:"created_by,omitempty"`
	Created   time.Time `json:"created"`
	Expires   time.Time `json:"expires"`
}

func toPreviewView(e preview.Entry) previewView {
	return previewView{Token: e.Token, Domain: e.Domain, URL: e.URL(), CreatedBy: e.CreatedBy, Created: e.Created, Expires: e.Expires}
}

// previewDomainAllowed applies the domain endpoints' ownership rule: admins
// and single-key mode manage every domain, other roles only their own.
func (s *Server) previewDomainAllowed(r *http.Request, host string) bool {
	user, ok := auth.UserFromContext(r.Context())
	if !ok || user.Role == auth.RoleAdmin {
		return true
	}
	if am := s.getAuthMgr(); am != nil {
		return am.CanManageDomain(user, host)
	}
	return true
}

func previewUser(r *http.Request) string {
	if user, ok := auth.UserFromContext(r.Context()); ok {
		return user.Username
	}
	return "admin"
}

// dropPreviewsIfGone removes the preview links of host once no configured
// domain has that name any more (deleted or renamed).
func (s *Server) dropPreviewsIfGone(host string) {
	if s.previews == nil {
		return
	}
	host = domainutil.NormalizeDomainHostname(host)
	if s.previewDomainConfigured(host) {
		return
	}
	if n, err := s.previews.RemoveDomain(host); err != nil {
		s.logger.Error("preview links of a removed domain not deleted", "domain", host, "error", err)
	} else if n > 0 {
		s.logger.Info("preview links of a removed domain deleted", "domain", host, "count", n)
	}
}

// dropPreviewsOfRemovedDomains removes the links of every domain no longer
// configured, after any domain change: software uninstall and clone rollback
// remove a domain without going through delete or rename (F72204).
func (s *Server) dropPreviewsOfRemovedDomains() {
	if s.previews == nil {
		return
	}
	s.configMu.RLock()
	hosts := make([]string, len(s.config.Domains))
	for i := range s.config.Domains {
		hosts[i] = s.config.Domains[i].Host
	}
	s.configMu.RUnlock()
	if n, err := s.previews.RetainDomains(hosts); err != nil {
		s.logger.Error("preview links of removed domains not deleted", "error", err)
	} else if n > 0 {
		s.logger.Info("preview links of removed domains deleted", "count", n)
	}
}

// previewDomainConfigured reports whether a configured domain has the
// normalized name host.
func (s *Server) previewDomainConfigured(host string) bool {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	for i := range s.config.Domains {
		if domainutil.NormalizeDomainHostname(s.config.Domains[i].Host) == host {
			return true
		}
	}
	return false
}

// previewAuditHost is the link's hostname for the audit log with most of the
// token, the link's credential, masked: the audit log is readable by every
// admin and kept on disk (F72202, as F10101 does for webhook URLs).
func previewAuditHost(e preview.Entry) string {
	if len(e.Token) < 8 {
		return strings.Replace(e.Host, e.Token, "****", 1)
	}
	return strings.Replace(e.Host, e.Token, e.Token[:4]+"****", 1)
}

// handlePreviewCreate is POST /api/v1/domains/{host}/preview with
// {"hours": 24, "base_domain": ""}.
func (s *Server) handlePreviewCreate(w http.ResponseWriter, r *http.Request) {
	host, ok := s.previewHostGate(w, r, auth.PermDomainUpdate, "preview.create")
	if !ok {
		return
	}
	var req struct {
		Hours      int    `json:"hours"`
		BaseDomain string `json:"base_domain"`
		// Port is the public HTTP port when it differs from the listener's
		// (NAT, a container port mapping); only used to build the URL.
		Port int `json:"port"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
	}
	if req.Hours == 0 {
		req.Hours = 24
	}
	if req.Hours < 1 || req.Hours > int(preview.MaxTTL/time.Hour) {
		jsonError(w, "hours must be between 1 and 168", http.StatusBadRequest)
		return
	}

	s.configMu.RLock()
	httpListen := s.config.Global.HTTPListen
	var found, wildcard, redirect, cfOnly, mtls bool
	for i := range s.config.Domains {
		d := &s.config.Domains[i]
		if domainutil.NormalizeDomainHostname(d.Host) == host {
			found = true
			host = d.Host // the router's spelling, which the HTTP listener looks up
			wildcard = strings.HasPrefix(d.Host, "*.")
			redirect = d.Type == "redirect"
			cfOnly = d.Security.CloudflareOnly
			mtls = d.SSL.ClientCA != "" && d.SSL.ClientAuth == "require"
			break
		}
	}
	s.configMu.RUnlock()
	switch {
	case !found:
		jsonError(w, "domain not found", http.StatusNotFound)
		return
	case wildcard:
		jsonError(w, "a wildcard domain has no single site to preview", http.StatusBadRequest)
		return
	case redirect:
		jsonError(w, "a redirect domain has no site to preview", http.StatusBadRequest)
		return
	case cfOnly:
		jsonError(w, "this domain only accepts requests through Cloudflare, so a direct preview link cannot reach it", http.StatusBadRequest)
		return
	case mtls:
		jsonError(w, "this domain requires a client certificate, which a plain-HTTP preview link cannot carry", http.StatusBadRequest)
		return
	case strings.TrimSpace(httpListen) == "":
		jsonError(w, "previews are served on the HTTP listener, which is not enabled (global.http_listen)", http.StatusBadRequest)
		return
	}
	// The base domain decides which DNS name serves the site: a reseller
	// naming another customer's domain (with wildcard DNS here) would publish
	// their site under it and share its cookies. Only an admin picks one.
	if (strings.TrimSpace(req.BaseDomain) != "" || req.Port != 0) && !s.isAdmin(r) {
		jsonError(w, "only an admin can set base_domain or port", http.StatusForbidden)
		return
	}
	port := "80"
	if _, p, err := net.SplitHostPort(httpListen); err == nil && p != "" {
		port = p
	}
	if req.Port < 0 || req.Port > 65535 {
		jsonError(w, "port must be between 1 and 65535", http.StatusBadRequest)
		return
	}
	if req.Port > 0 {
		port = strconv.Itoa(req.Port)
	}

	base := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(req.BaseDomain), "."))
	if base != "" {
		if !previewBaseRe.MatchString(base) || len(base) > 190 {
			jsonError(w, "base_domain must be a DNS name such as preview.example.com", http.StatusBadRequest)
			return
		}
	} else {
		base = preview.SSLIPBase(previewPublicIP())
		if base == "" {
			jsonError(w, "could not detect this server's public IP; give a base_domain whose wildcard DNS points here", http.StatusServiceUnavailable)
			return
		}
	}

	e, err := s.previews.Create(host, base, port, previewUser(r), time.Duration(req.Hours)*time.Hour)
	if err != nil {
		s.RecordAuditR(r, "preview.create", "domain: "+host+" — "+err.Error(), false)
		jsonError(w, "could not create preview link: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// The domain may have been deleted while this request ran (public IP
	// detection makes outbound requests); its delete dropped the links it saw,
	// not this one, which a domain added later under that name would inherit
	// (F72201). Checked after the link is stored, so a delete that lands later
	// finds it.
	if !s.previewDomainConfigured(domainutil.NormalizeDomainHostname(host)) {
		_, _ = s.previews.Revoke(e.Token)
		s.RecordAuditR(r, "preview.create", "domain: "+host+" — domain removed meanwhile", false)
		jsonError(w, "domain not found", http.StatusNotFound)
		return
	}
	s.RecordAuditR(r, "preview.create", "domain: "+host+" host: "+previewAuditHost(e)+" expires: "+e.Expires.Format(time.RFC3339), true)
	jsonResponse(w, toPreviewView(e))
}

// previewHostGate checks the {host} of a preview route: the permission, then
// that the caller may manage that domain (before anything else can answer,
// so a stranger always gets 403), then that previews are available. It
// returns the normalized host.
func (s *Server) previewHostGate(w http.ResponseWriter, r *http.Request, perm auth.Permission, action string) (string, bool) {
	if !s.domainHandler.RequirePermission(w, r, perm) {
		return "", false
	}
	host := domainutil.NormalizeDomainHostname(r.PathValue("host"))
	if !s.previewDomainAllowed(r, host) {
		if action != "" {
			s.RecordAuditR(r, action, "domain: "+host+" (forbidden)", false)
		}
		jsonError(w, "forbidden: cannot manage this domain", http.StatusForbidden)
		return "", false
	}
	if s.previews == nil {
		jsonError(w, "website preview is not available", http.StatusServiceUnavailable)
		return "", false
	}
	return host, true
}

// handlePreviewList is GET /api/v1/domains/{host}/previews.
func (s *Server) handlePreviewList(w http.ResponseWriter, r *http.Request) {
	host, ok := s.previewHostGate(w, r, auth.PermDomainRead, "")
	if !ok {
		return
	}
	out := []previewView{}
	for _, e := range s.previews.List() {
		if domainutil.NormalizeDomainHostname(e.Domain) == host {
			out = append(out, toPreviewView(e))
		}
	}
	jsonResponse(w, out)
}

// handlePreviewRevoke is DELETE /api/v1/domains/{host}/previews/{token}.
func (s *Server) handlePreviewRevoke(w http.ResponseWriter, r *http.Request) {
	host, ok := s.previewHostGate(w, r, auth.PermDomainUpdate, "preview.revoke")
	if !ok {
		return
	}
	token := r.PathValue("token")
	e, found := s.previews.Get(token)
	if !found || domainutil.NormalizeDomainHostname(e.Domain) != host {
		jsonError(w, "preview link not found", http.StatusNotFound)
		return
	}
	if _, err := s.previews.Revoke(token); err != nil {
		s.RecordAuditR(r, "preview.revoke", "domain: "+e.Domain+" host: "+previewAuditHost(e)+" — "+err.Error(), false)
		jsonError(w, "could not revoke preview link: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.RecordAuditR(r, "preview.revoke", "domain: "+e.Domain+" host: "+previewAuditHost(e), true)
	jsonResponse(w, map[string]string{"status": "revoked"})
}
