package admin

import (
	"net/http"
	"path/filepath"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/domainroot"
	"github.com/uwaserver/uwas/internal/pathsafe"
)

// defaultRootOwner returns the host of a configured domain that the caller may
// not manage and whose document root shares files with the default directory of
// hostname, or "". A hostname without a domain of its own resolves to
// <web_root>/<hostname>/public_html, which can be the docroot of a site that
// was renamed or that an admin placed there; being assigned the free hostname
// gives no right to that site's files (F72973).
func (s *Server) defaultRootOwner(r *http.Request, hostname string) string {
	s.configMu.RLock()
	webRoot := s.config.Global.WebRoot
	domains := append([]config.Domain(nil), s.config.Domains...)
	s.configMu.RUnlock()
	if webRoot == "" {
		webRoot = "/var/www"
	}
	def := domainroot.Fallback(webRoot, hostname)
	if def == "" {
		return ""
	}
	for _, d := range domains {
		if d.Root == "" || s.canAccessDomain(r, d.Host) {
			continue
		}
		if pathsafe.IsWithinBaseResolved(def, d.Root) {
			return d.Host
		}
		// A site on web_root itself (or above it) holds every default
		// directory; that does not make them its own.
		if pathsafe.IsWithinBaseResolved(d.Root, def) && !pathsafe.IsWithinBaseResolved(d.Root, filepath.Clean(webRoot)) {
			return d.Host
		}
	}
	return ""
}

// requireDomainFilesAccess is requireDomainAccess for routes that work on the
// files (or the SFTP account) of a hostname that may have no domain yet.
func (s *Server) requireDomainFilesAccess(w http.ResponseWriter, r *http.Request, domain, action string) bool {
	if !s.requireDomainAccess(w, r, domain, action) {
		return false
	}
	s.configMu.RLock()
	configured := false
	for _, d := range s.config.Domains {
		if sameConfiguredHost(d.Host, domain) {
			configured = true
			break
		}
	}
	s.configMu.RUnlock()
	if configured || s.defaultRootOwner(r, domain) == "" {
		return true
	}
	s.recordAuditR(r, action, "domain: "+domain+" (default directory belongs to another site)", false)
	jsonError(w, "forbidden: the default directory of this hostname belongs to another site", http.StatusForbidden)
	return false
}
