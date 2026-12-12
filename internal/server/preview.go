package server

import (
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/domainutil"
	"github.com/uwaserver/uwas/internal/preview"
)

// requestIsHTTPS reports whether r is (or, for a preview of an HTTPS site,
// stands in for) an HTTPS request.
func requestIsHTTPS(r *http.Request) bool {
	return r.TLS != nil || preview.ForcedHTTPS(r.Context())
}

// servePreviewHost answers a request whose Host is a preview hostname (#124).
// It reports false when r is not for a preview, so the caller goes on as
// usual.
func (s *Server) servePreviewHost(w http.ResponseWriter, r *http.Request) bool {
	if s.previews == nil {
		return false
	}
	entry, status := s.previews.Lookup(r.Host)
	switch status {
	case preview.NotPreview:
		return false
	case preview.Expired:
		previewGone(w, "This preview link has expired.")
		return true
	}
	// The link names its domain; look that up again rather than trusting the
	// router's answer for the preview name. A domain deleted or renamed since
	// would otherwise fall through to the router's fallback, the first
	// configured site, and show another tenant's site under the link.
	domain, configured := s.vhosts.LookupWithStatus(entry.Domain)
	if !configured || domain == nil || !strings.EqualFold(domain.Host, entry.Domain) || domain.Type == "redirect" {
		previewGone(w, "This preview link is no longer valid.")
		return true
	}

	primary := domain.Host
	if ch, ok := canonicalHostname(domain, domain.Host); ok {
		primary = ch
	}
	sslEnabled := domain.SSL.Mode == "auto" || domain.SSL.Mode == "manual"
	realHTTPS := sslEnabled && (domain.SSL.ForceSSL || s.tlsMgr.HasCert(domain.Host))

	rw := preview.NewRewriter(previewRealNames(domain, primary), primary, realHTTPS, previewAuthority(entry, r.Host))
	r2 := preview.PrepareRequest(r, rw, primary, realHTTPS)
	pw := preview.NewResponseWriter(w, rw, r2.Method)
	s.handler.ServeHTTP(pw, r2)
	pw.Finish()
	return true
}

// previewRealNames lists the hostnames whose URLs are rewritten to the
// preview: the canonical name first, the domain, its www/apex twin and its
// exact aliases.
func previewRealNames(domain *config.Domain, primary string) []string {
	names := []string{primary, domain.Host}
	if apex, www, ok := domainutil.ApexAndWWWHost(domain.Host); ok {
		names = append(names, apex, www)
	}
	for _, a := range domain.Aliases {
		a = cache.NormalizeHost(a)
		if a == "" || strings.HasPrefix(a, "*.") {
			continue
		}
		if h, _, err := net.SplitHostPort(a); err == nil {
			a = h
		}
		names = append(names, a)
	}
	return names
}

// previewAuthority is the preview name with the port the client used: behind
// NAT or a container port mapping (the WordPress example publishes :80 as
// :18080) the listener's own port is not the one in the browser. Only the
// port comes from the request; the name is the stored one.
func previewAuthority(entry preview.Entry, reqHost string) string {
	if _, port, err := net.SplitHostPort(reqHost); err == nil && port != "" && port != "80" {
		if n, err := strconv.Atoi(port); err == nil && n > 0 && n < 65536 {
			return entry.Host + ":" + strconv.Itoa(n)
		}
	}
	return entry.Host
}

// dropRemovedDomainPreviews deletes the preview links of domains that are no
// longer configured (F72200): the panel's delete and rename drop them, but a
// domain removed from the config file and reloaded kept them, and the same
// name added again, perhaps for another customer, was served on the old link.
func (s *Server) dropRemovedDomainPreviews(domains []config.Domain) {
	if s.previews == nil {
		return
	}
	hosts := make([]string, len(domains))
	for i := range domains {
		hosts[i] = domains[i].Host
	}
	if n, err := s.previews.RetainDomains(hosts); err != nil {
		s.logger.Error("preview links of removed domains not deleted", "error", err)
	} else if n > 0 {
		s.logger.Info("preview links of removed domains deleted", "count", n)
	}
}

func previewGone(w http.ResponseWriter, msg string) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(http.StatusGone)
	_, _ = w.Write([]byte(msg + "\n"))
}
