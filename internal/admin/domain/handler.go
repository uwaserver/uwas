// Package domain provides admin API handlers for domain CRUD, unknown-domain
// management, and per-domain raw YAML editing. Extracted from the admin
// package following the established Deps-interface pattern.
package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/cronjob"
	"github.com/uwaserver/uwas/internal/domainutil"
	"github.com/uwaserver/uwas/internal/pathsafe"
	"github.com/uwaserver/uwas/internal/phpmanager"
	"github.com/uwaserver/uwas/internal/siteuser"
	"github.com/uwaserver/uwas/internal/webhook"
	"gopkg.in/yaml.v3"
)

// Deps is the interface the sub-package needs from the admin Server.
type Deps interface {
	// Auth
	RequirePermission(w http.ResponseWriter, r *http.Request, perm auth.Permission) bool
	RequirePin(w http.ResponseWriter, r *http.Request) bool
	// Config access
	ConfigDomains() []config.Domain
	WebRoot() string
	DomainsDir() string
	ConfigPath() string
	// Config mutation (caller manages locking)
	LockConfig()
	UnlockConfig()
	ConfigPtr() *config.Config
	// File I/O
	PersistConfig() error
	DomainFilePath(host string) (string, error)
	RemoveDomainFile(host string)
	AtomicWriteFile(path string, data []byte, perm os.FileMode) error
	// PHP manager (may be nil)
	PHPManager() *phpmanager.Manager
	CronMonitor() *cronjob.Monitor
	CachePurgeByTag(tag string) int
	// Unknown host tracker
	UnknownHostAvailable() bool
	UnknownHostList() []any
	UnknownHostBlock(host string)
	UnknownHostUnblock(host string)
	UnknownHostDismiss(host string)
	// Webhook
	WebhookFire(event webhook.EventType, payload map[string]any)
	// Logging
	LogInfo(msg string, args ...any)
	LogWarn(msg string, args ...any)
	LogError(msg string, args ...any)
	// Audit
	RecordAudit(r *http.Request, action, detail string, success bool)
	// Lifecycle
	NotifyDomainChange()
	Reload() error
	// Auth helpers
	UserFromContext(r *http.Request) (*auth.User, bool)
	CanManageDomain(user *auth.User, domain string) bool
}

// Handler holds domain admin API handlers.
type Handler struct {
	deps Deps
}

// New creates a domain Handler.
func New(deps Deps) *Handler {
	return &Handler{deps: deps}
}

// RequirePermission delegates to the embedded Deps implementation so callers
// that hold a *Handler (e.g. Server.domainHandler) can perform permission
// checks without accessing the unexported deps field.
func (h *Handler) RequirePermission(w http.ResponseWriter, r *http.Request, perm auth.Permission) bool {
	return h.deps.RequirePermission(w, r, perm)
}

// ── Helpers ──

func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func parsePagination(r *http.Request) (limit, offset int) {
	limit = 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := parseInt(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 500 {
		limit = 500
	}
	offset = 0
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := parseInt(v); err == nil && n >= 0 {
			offset = n
		}
	}
	return
}

func parseInt(s string) (int, error) {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not a number")
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

func paginateSlice[T any](items []T, limit, offset int) ([]T, int) {
	total := len(items)
	if offset >= total {
		return []T{}, total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return items[offset:end], total
}

// ── Domain validation ──

func validateDomainConfig(d *config.Domain, deps Deps) error {
	if err := config.ValidateDomain(d); err != nil {
		return err
	}
	webRoot := "/var/www"
	if w := deps.WebRoot(); w != "" {
		webRoot = w
	}
	if d.Type == "php" {
		mgr := deps.PHPManager()
		if mgr != nil {
			phpStatus := mgr.Status()
			activePHP := 0
			for _, p := range phpStatus {
				if !p.Disabled {
					activePHP++
				}
			}
			if activePHP == 0 {
				return fmt.Errorf("no active PHP versions available — install or enable PHP first")
			}
		}
	}
	if d.Root != "" && d.Type != "redirect" {
		if !pathsafe.IsWithinBase(webRoot, d.Root) || !pathsafe.IsWithinBaseResolved(webRoot, d.Root) {
			return fmt.Errorf("root path must be under %s (got %s)", webRoot, d.Root)
		}
	}
	return manualCertFileError(d, nil)
}

// manualCertFileError reports a manual-mode certificate or key file that does
// not exist. ValidateDomain never looks at the disk, so Add and Update saved a
// path the whole-config validation (and RawPut) refuses, and the next start
// failed to load the config. prev is the stored domain on an update: a cert and
// key it already had are left alone, so editing an unrelated field of a domain
// whose certificate was removed from disk stays possible.
func manualCertFileError(d, prev *config.Domain) error {
	if d.SSL.Mode != "manual" {
		return nil
	}
	check := func(name, path, old string) error {
		if path == "" || (prev != nil && prev.SSL.Mode == "manual" && path == old) {
			return nil
		}
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("ssl.%s file %q not found: %v", name, path, err)
		}
		return nil
	}
	var oldCert, oldKey string
	if prev != nil {
		oldCert, oldKey = prev.SSL.Cert, prev.SSL.Key
	}
	if err := check("cert", d.SSL.Cert, oldCert); err != nil {
		return err
	}
	return check("key", d.SSL.Key, oldKey)
}

// ── Handlers ──

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	type domainInfo struct {
		Host           string   `json:"host"`
		MainHost       string   `json:"main_host,omitempty"`
		CanonicalHost  string   `json:"canonical_host,omitempty"`
		IP             string   `json:"ip,omitempty"`
		Aliases        []string `json:"aliases"`
		Type           string   `json:"type"`
		SSL            string   `json:"ssl"`
		ForceSSL       bool     `json:"force_ssl"`
		Root           string   `json:"root,omitempty"`
		CloudflareOnly bool     `json:"cloudflare_only"`
	}

	// The rule the domain's own routes apply, so a site is listed whichever way
	// its assignment is spelled (F73159).
	mayList := func(string) bool { return true }
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		mayList = func(host string) bool { return h.deps.CanManageDomain(user, host) }
	}

	domains := make([]domainInfo, 0)
	seenHosts := make(map[string]struct{})
	for _, d := range h.deps.ConfigDomains() {
		displayHost := domainutil.CanonicalDomainHostname(d.Host)
		if displayHost == "" {
			displayHost = domainutil.NormalizeDomainHostname(d.Host)
		}
		if domainutil.IsImplicitWWWRedirectForDomains(d, h.deps.ConfigDomains()) {
			continue
		}
		if _, ok := seenHosts[displayHost]; ok {
			continue
		}
		seenHosts[displayHost] = struct{}{}
		if !mayList(d.Host) && !mayList(displayHost) {
			continue
		}
		aliases := domainutil.PublicDomainAliases(d)
		if aliases == nil {
			aliases = []string{}
		}
		domains = append(domains, domainInfo{
			Host:           displayHost,
			MainHost:       domainutil.MainDomainHostname(d),
			CanonicalHost:  domainutil.NormalizeCanonicalHostPreference(d.CanonicalHost),
			IP:             d.IP,
			Aliases:        aliases,
			Type:           d.Type,
			SSL:            d.SSL.Mode,
			ForceSSL:       d.SSL.ForceSSL,
			Root:           d.Root,
			CloudflareOnly: d.Security.CloudflareOnly,
		})
	}
	limit, offset := parsePagination(r)
	domains, total := paginateSlice(domains, limit, offset)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"items":  domains,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func (h *Handler) Add(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequirePermission(w, r, auth.PermDomainCreate) {
		return
	}
	// Check reseller permission on body host before processing
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		if qHost := r.URL.Query().Get("host"); qHost != "" {
			if !h.deps.CanManageDomain(user, qHost) {
				h.deps.RecordAudit(r, "domain.create", "domain: "+qHost+" (forbidden)", false)
				jsonError(w, "forbidden: cannot manage this domain", http.StatusForbidden)
				return
			}
		}
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	var d config.Domain
	if err := decodeDomainBody(body, &d); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Parse alias options from raw body
	aliasOpts, err := parseAliasOptions(body)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Redirect domains cannot have aliases
	if d.Type == string(config.DomainTypeRedirect) && len(d.Aliases) > 0 {
		jsonError(w, "redirect domains cannot have aliases; create separate redirect domains instead", http.StatusBadRequest)
		return
	}
	if err := domainutil.ValidateRequestedDomainAliases(d.Host, d.Aliases); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	domainutil.NormalizeDomainHostnames(&d)
	if err := domainutil.ValidateRequestedDomainAliases(d.Host, d.Aliases); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Apply canonical preference
	var redirectAliases []string
	if d.Type != string(config.DomainTypeRedirect) {
		apex, _, ok := domainutil.ApexAndWWWHost(domainutil.NormalizeDomainHostname(d.Host))
		if ok {
			d.Host = apex
			if aliasOpts.canonicalHostSet {
				d.CanonicalHost = aliasOpts.canonicalHost
			} else {
				d.CanonicalHost = domainutil.NormalizeCanonicalHostPreference(d.CanonicalHost)
			}
			domainutil.NormalizeDomainHostnames(&d)
		}
	}
	if aliasOpts.redirect {
		redirectAliases = append(redirectAliases, d.Aliases...)
		d.Aliases = nil
	}
	redirectAliases = domainutil.UniqueNormalizedHostnames(redirectAliases)

	// Check reseller permission on parsed body host
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		if !h.deps.CanManageDomain(user, d.Host) {
			h.deps.RecordAudit(r, "domain.create", "domain: "+d.Host+" (forbidden)", false)
			jsonError(w, "forbidden: cannot manage this domain", http.StatusForbidden)
			return
		}
		if alias := h.unassignedAlias(user, d.Host, nil, h.deps.ConfigDomains(), d.Aliases, redirectAliases); alias != "" {
			h.deps.RecordAudit(r, "domain.create", "domain: "+d.Host+" (forbidden alias: "+alias+")", false)
			jsonError(w, "forbidden: cannot attach hostname "+alias+" (not assigned to you)", http.StatusForbidden)
			return
		}
		// The panel's PHP and WordPress templates always post php.fpm_address,
		// and Add assigns the pool itself below, so a non-admin's value is
		// dropped rather than refused: refusing it made creating a PHP site
		// from the panel impossible for a reseller (F2950).
		d.PHP.FPMAddress = ""
		if key := webAccessFieldChange(nil, d); key != "" {
			h.deps.RecordAudit(r, "domain.create", "domain: "+d.Host+" (forbidden field: "+key+")", false)
			jsonError(w, "forbidden: cannot set field "+key, http.StatusForbidden)
			return
		}
		createRoot := h.deps.WebRoot()
		if createRoot == "" {
			createRoot = "/var/www"
		}
		if key := addForbiddenField(d, createRoot); key != "" {
			h.deps.RecordAudit(r, "domain.create", "domain: "+d.Host+" (forbidden field: "+key+")", false)
			jsonError(w, "forbidden: cannot set field "+key, http.StatusForbidden)
			return
		}
		// The default docroot may already serve another customer's site (F72973).
		if o, ok := h.deps.(interface {
			DefaultRootOwner(r *http.Request, hostname string) string
		}); ok && o.DefaultRootOwner(r, d.Host) != "" {
			h.deps.RecordAudit(r, "domain.create", "domain: "+d.Host+" (default directory belongs to another site)", false)
			jsonError(w, "forbidden: the default directory of this hostname belongs to another site", http.StatusForbidden)
			return
		}
	}

	if d.Host == "" {
		jsonError(w, "host is required", http.StatusBadRequest)
		return
	}
	if !domainutil.IsValidHostname(d.Host) {
		jsonError(w, "invalid hostname: must be a valid domain name", http.StatusBadRequest)
		return
	}
	if d.Type == "" {
		d.Type = "static"
	}
	if d.SSL.Mode == "" {
		d.SSL.Mode = "auto"
	}
	if !domainutil.DomainTypeUsesWebRoot(d.Type) {
		d.Root = ""
	}
	if err := validateDomainConfig(&d, h.deps); err != nil {
		jsonError(w, "validation failed: "+err.Error(), http.StatusBadRequest)
		return
	}

	webRoot := h.deps.WebRoot()
	if webRoot == "" {
		webRoot = "/var/www"
	}
	if domainutil.DomainTypeUsesWebRoot(d.Type) && d.Root == "" {
		d.Root = filepath.Join(webRoot, d.Host, "public_html")
	}

	if d.Type == "app" {
		jsonError(w, "type=app is no longer supported. Create the app via /api/v1/apps then add a type=proxy domain with apps://<name> upstream.", http.StatusBadRequest)
		return
	}

	// New static sites cache by default. The cache is by a wide margin the
	// largest response-time win available — the uncached static path spends
	// most of a request in open/stat syscalls — and leaving it off by default
	// meant most sites never got it.
	//
	// Static only. Defaulting a php or proxy domain to cached would hand
	// stale dynamic output to an operator who never asked for caching.
	//
	// An explicit "cache" object in the request wins, including
	// `{"enabled": false}`: presence of the key is the signal, so this only
	// fills a gap and never overrides an intent. Type is still empty here
	// when the caller omitted it; applyDefaults settles it to static on load,
	// so treat empty the same way.
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(body, &raw)
	if !rawHas(raw, "cache") && (d.Type == "" || d.Type == string(config.DomainTypeStatic)) {
		d.Cache.Enabled = true
	}

	// Check for duplicate hostnames. Every check runs before cfg.Domains is
	// touched, so a rejected Add leaves the live config unchanged.
	h.deps.LockConfig()
	cfg := h.deps.ConfigPtr()
	wwwHost := domainutil.ImplicitWWWHostname(d.Host)
	for _, existing := range cfg.Domains {
		// The implicit www redirect for this host is replaced below, not a duplicate.
		if domainutil.IsCanonicalRedirectAliasDomain(existing, wwwHost, d.Host) {
			continue
		}
		conflict := domainutil.SameHostname(existing.Host, d.Host)
		for _, alias := range existing.Aliases {
			if domainutil.SameHostname(alias, d.Host) {
				conflict = true
			}
		}
		if conflict {
			h.deps.UnlockConfig()
			h.deps.RecordAudit(r, "domain.create", "domain: "+d.Host+" (duplicate)", false)
			jsonError(w, fmt.Sprintf("hostname %q is already configured", d.Host), http.StatusConflict)
			return
		}
	}
	// Check redirect aliases for conflicts with existing hosts and aliases
	for _, alias := range redirectAliases {
		if conflict := domainutil.FindDomainHostnameConflictAllowingRedirect(cfg.Domains, -1, alias, d.Host); conflict != "" {
			h.deps.UnlockConfig()
			jsonError(w, fmt.Sprintf("alias %q is already configured", alias), http.StatusConflict)
			return
		}
	}
	// Remove implicit www redirect domains for this host
	replaced := implicitWWWRedirectHosts(cfg.Domains, d.Host, -1)
	domainutil.RemoveImplicitWWWRedirectDomains(&cfg.Domains, d.Host, -1)
	cfg.Domains = append(cfg.Domains, d)
	// Add redirect alias domains
	if len(redirectAliases) > 0 {
		domainutil.UpsertCanonicalRedirectAliasDomains(&cfg.Domains, len(cfg.Domains)-1, redirectAliases, d.Host, aliasOpts.redirectCode, aliasOpts.preservePath)
	}
	h.deps.UnlockConfig()
	// A replaced redirect's domains.d file must go too, or the next load sees
	// it alongside the new domain as a duplicate host.
	for _, rh := range replaced {
		h.deps.RemoveDomainFile(rh)
	}

	// The web root and the PHP worker come after the duplicate check: an Add it
	// refuses otherwise wrote a placeholder index.html into the live site's
	// docroot, left a worker on it and reset its pool choice (F72781).

	// Create web root + placeholder
	if d.Root != "" {
		if err := os.MkdirAll(d.Root, 0755); err != nil {
			h.deps.LogWarn("failed to create web root", "path", d.Root, "error", err)
		}
		idx := filepath.Join(d.Root, "index.html")
		placeholder := fmt.Sprintf(`<!DOCTYPE html>
<html><head><title>%s</title></head>
<body style="font-family:system-ui;display:flex;justify-content:center;align-items:center;min-height:100vh;margin:0;background:#0f172a;color:#e2e8f0">
<div style="text-align:center"><h1>%s</h1><p style="color:#94a3b8">Site is ready. Upload your files via SFTP or place them in:<br><code>%s</code></p></div>
</body></html>`, d.Host, d.Host, d.Root)
		// O_EXCL: a symlink (even a dangling one planted in a reused
		// docroot) must never be followed to create a file elsewhere.
		if f, err := os.OpenFile(idx, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644); err == nil {
			if _, err := f.WriteString(placeholder); err != nil {
				h.deps.LogWarn("failed to write domain placeholder index.html", "path", idx, "error", err)
			}
			f.Close()
		} else if !os.IsExist(err) {
			h.deps.LogWarn("failed to write domain placeholder index.html", "path", idx, "error", err)
		}
		if runtime.GOOS == "linux" {
			parentDir := filepath.Dir(d.Root)
			if err := os.MkdirAll(filepath.Join(parentDir, "logs"), 0755); err != nil {
				h.deps.LogWarn("failed to create domain logs directory", "path", filepath.Join(parentDir, "logs"), "error", err)
			} else {
				h.deps.LogInfo("created domain dirs", "root", d.Root)
			}
		}
	}

	// PHP auto-assign
	if d.Type == "php" && h.assignPHP(&d) {
		h.deps.LockConfig()
		cfg := h.deps.ConfigPtr()
		if i := findDomainIndex(cfg.Domains, d.Host); i >= 0 && cfg.Domains[i].Host == d.Host {
			cfg.Domains[i].PHP.FPMAddress = d.PHP.FPMAddress
			cfg.Domains[i].PHP.Version = d.PHP.Version
		}
		h.deps.UnlockConfig()
	}

	perr := h.notifyChange()
	h.deps.RecordAudit(r, "domain.create", persistDetail("domain: "+d.Host, perr), perr == nil)
	h.deps.WebhookFire(webhook.EventDomainAdd, map[string]any{"host": d.Host, "type": d.Type, "root": d.Root})
	if perr != nil {
		jsonError(w, "domain created but could not be persisted: "+perr.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(d)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequirePermission(w, r, auth.PermDomainDelete) {
		return
	}
	if !h.deps.RequirePin(w, r) {
		return
	}
	host := domainutil.CanonicalDomainHostname(r.PathValue("host"))

	// Enforce domain ownership: non-admin users can only delete their own domains.
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		allowed := false
		for _, d := range user.Domains {
			if domainutil.SameHostname(d, host) {
				allowed = true
				break
			}
		}
		if !allowed {
			h.deps.RecordAudit(r, "domain.delete", "domain: "+host+" (not owned)", false)
			jsonError(w, "domain not found", http.StatusNotFound)
			return
		}
	}

	if r.URL.Query().Get("confirm") != "true" {
		jsonError(w, "missing confirmation: add ?confirm=true", http.StatusBadRequest)
		return
	}
	if host == "localhost" || host == "127.0.0.1" {
		jsonError(w, "cannot delete default domain: "+host, http.StatusForbidden)
		return
	}

	h.deps.LockConfig()
	cfg := h.deps.ConfigPtr()
	found := false
	var domainRoot, storedHost string
	var otherRoots []string
	if i := findDomainIndex(cfg.Domains, host); i >= 0 {
		domainRoot = cfg.Domains[i].Root
		storedHost = cfg.Domains[i].Host
		cfg.Domains = append(cfg.Domains[:i], cfg.Domains[i+1:]...)
		found = true
		for _, d := range cfg.Domains {
			if d.Root != "" {
				otherRoots = append(otherRoots, d.Root)
			}
		}
	}
	h.deps.UnlockConfig()

	if found && domainRoot != "" {
		pathsafe.InvalidateBase(domainRoot)
	}
	if !found {
		h.deps.RecordAudit(r, "domain.delete", "domain: "+host+" (not found)", false)
		jsonError(w, "domain not found", http.StatusNotFound)
		return
	}

	// The file carries the stored host: a "www." record found under its
	// www-stripped key was otherwise left on disk and loaded again (F64101).
	h.deps.RemoveDomainFile(storedHost)

	// The PHP worker belongs to the domain: stopping it and dropping the
	// assignment loses nothing, so it does not wait for the opt-in cleanup.
	// Left behind, a php-cgi process kept listening for a hostname that no
	// longer exists and the next tenant given the name inherited its per-domain
	// php.ini overrides and worker address (F51100).
	// The worker is assigned under the stored host: a "www." record found by
	// its www-stripped key otherwise kept running after the delete (F64500).
	if mgr := h.deps.PHPManager(); mgr != nil {
		_ = mgr.StopDomain(storedHost)
		mgr.UnassignDomain(storedHost)
	}

	var cleanupErrs, removed, kept []string
	if r.URL.Query().Get("cleanup") == "true" {
		h.deps.CachePurgeByTag(cache.SiteTag(host))
		// A failed step is reported, not dropped: the cron jobs or the SFTP
		// account would otherwise outlive the domain with a "deleted" answer
		// (F63003).
		// Jobs are labelled with the stored host (the dashboard offers it), so
		// a "www." record reached by its stripped key kept its jobs and
		// history; both spellings name this one domain (F65400).
		cronHosts := []string{storedHost}
		if host != storedHost {
			cronHosts = append(cronHosts, host)
		}
		for _, ch := range cronHosts {
			if err := cronjob.RemoveByDomain(ch); err != nil {
				cleanupErrs = append(cleanupErrs, "cron jobs: "+err.Error())
				break
			}
		}
		if mon := h.deps.CronMonitor(); mon != nil {
			for _, ch := range cronHosts {
				mon.ClearDomain(ch)
			}
		}
		// A hostname no account can be named after (a wildcard) has nothing to delete.
		if err := siteuser.DeleteUser(host); err != nil && !errors.Is(err, siteuser.ErrInvalidInput) {
			cleanupErrs = append(cleanupErrs, "site user: "+err.Error())
		}
		// "Delete files" used to remove nothing on disk while the dashboard
		// reported "deleted with all files" (#143). The site directory goes
		// now, after the SFTP account whose home it is.
		dir, keep, err := removeSiteDir(h.deps.WebRoot(), storedHost, domainRoot, otherRoots)
		switch {
		case err != nil:
			cleanupErrs = append(cleanupErrs, "site files: "+err.Error())
		case dir != "":
			removed = append(removed, dir)
		case keep != "":
			kept = append(kept, keep)
		}
	}

	perr := h.notifyChange()
	detail := persistDetail("domain: "+host, perr)
	if len(cleanupErrs) > 0 {
		detail += " (cleanup incomplete: " + strings.Join(cleanupErrs, "; ") + ")"
	}
	h.deps.RecordAudit(r, "domain.delete", detail, perr == nil && len(cleanupErrs) == 0)
	h.deps.WebhookFire(webhook.EventDomainDelete, map[string]any{"host": host})
	if perr != nil {
		jsonError(w, "domain deleted but could not be persisted: "+perr.Error(), http.StatusInternalServerError)
		return
	}
	if len(cleanupErrs) > 0 {
		jsonError(w, "domain deleted but cleanup incomplete: "+strings.Join(cleanupErrs, "; "), http.StatusInternalServerError)
		return
	}

	resp := map[string]any{"status": "deleted"}
	if removed != nil || kept != nil {
		resp["removed"] = append([]string{}, removed...)
		resp["kept"] = append([]string{}, kept...)
	}
	jsonResponse(w, resp)
}

// removeSiteDir deletes the per-site directory <webRoot>/<host> of a deleted
// domain. It returns the directory it removed, or the path it deliberately
// left alone (with no error) when removing it could take data that is not
// only this domain's:
//   - the domain's root is not inside <webRoot>/<host> (a custom root may be
//     shared or hold other data),
//   - the directory is a symlink or not a directory,
//   - another domain's root is inside it.
//
// A missing directory is nothing to do and returns "", "", nil.
func removeSiteDir(webRoot, host, domainRoot string, otherRoots []string) (removedDir, keptPath string, err error) {
	if webRoot == "" {
		webRoot = "/var/www"
	}
	if host == "" || strings.ContainsAny(host, `/\:*`) || strings.Contains(host, "..") {
		return "", "", nil
	}
	siteDir := filepath.Join(filepath.Clean(webRoot), host)
	if filepath.Dir(siteDir) != filepath.Clean(webRoot) {
		return "", "", nil
	}
	if domainRoot == "" || !pathsafe.IsWithinBase(siteDir, domainRoot) {
		if domainRoot != "" {
			return "", domainRoot, nil
		}
		return "", "", nil
	}
	fi, statErr := os.Lstat(siteDir)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return "", "", nil
		}
		return "", "", statErr
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return "", siteDir, nil
	}
	for _, other := range otherRoots {
		if pathsafe.IsWithinBase(siteDir, other) {
			return "", siteDir, nil
		}
	}
	pathsafe.InvalidateBase(siteDir)
	if err := os.RemoveAll(siteDir); err != nil {
		return "", "", fmt.Errorf("remove %s: %w", siteDir, err)
	}
	return siteDir, "", nil
}

// notifyChange applies a domain change and saves it. A server that can report
// the save failure does; any other Deps keeps the log-only behaviour.
func (h *Handler) notifyChange() error {
	if n, ok := h.deps.(interface{ NotifyDomainChangeErr() error }); ok {
		return n.NotifyDomainChangeErr()
	}
	h.deps.NotifyDomainChange()
	return nil
}

func persistDetail(detail string, err error) string {
	if err != nil {
		return detail + ": " + err.Error()
	}
	return detail
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	// Permission check must be acquired before LockConfig() to avoid a deadlock:
	// RequirePermission calls initAudit which acquires configMu.RLock, but a writer
	// already holding configMu cannot acquire RLock on the same RWMutex.
	if !h.deps.RequirePermission(w, r, auth.PermDomainUpdate) {
		return
	}
	host := domainutil.CanonicalDomainHostname(r.PathValue("host"))

	// Enforce domain ownership: non-admin users can only modify their own domains.
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		allowed := false
		for _, d := range user.Domains {
			if domainutil.SameHostname(d, host) {
				allowed = true
				break
			}
		}
		if !allowed {
			h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (not owned)", false)
			jsonError(w, "domain not found", http.StatusNotFound)
			return
		}
	}

	r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		jsonError(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	var d config.Domain
	if err := decodeDomainBody(body, &d); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	aliasOpts, err := parseAliasOptions(body)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Reject aliases on redirect domain type before merge
	if len(d.Aliases) > 0 && h.domainTypeForHost(host) == string(config.DomainTypeRedirect) {
		h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (redirect aliases rejected)", false)
		jsonError(w, "redirect domains cannot have aliases; create separate redirect domains instead", http.StatusBadRequest)
		return
	}
	if d.Host == "" {
		d.Host = host
	}
	domainutil.NormalizeDomainHostnames(&d)
	var redirectAliases []string
	if aliasOpts.redirect {
		redirectAliases = append(redirectAliases, d.Aliases...)
		d.Aliases = nil
	}
	// Only a host the request introduces is checked: the loader accepts hosts
	// (internationalised, underscores) that IsValidHostname refuses, and an
	// unchanged host must stay editable.
	if d.Host != "" && d.Host != host && !domainutil.IsValidHostname(d.Host) {
		jsonError(w, "invalid hostname", http.StatusBadRequest)
		return
	}

	var raw map[string]json.RawMessage
	_ = json.Unmarshal(body, &raw)
	replaceMode := r.URL.Query().Get("replace") == "true"

	// Non-admins must not mass-assign privilege-sensitive domain fields.
	// Root is constrained under web_root below, but sibling-tenant paths under
	// the same web_root would still pass that check.
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		h.dropUnchangedFields(host, &d, raw)
		for _, key := range []string{"root", "type", "proxy", "ip", "app", "redirect", "internal_aliases", "access_log", "webhook_secret"} {
			if rawHas(raw, key) {
				h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (forbidden field: "+key+")", false)
				jsonError(w, "forbidden: cannot update field "+key, http.StatusForbidden)
				return
			}
		}
		var cur *config.Domain
		if domains := h.deps.ConfigDomains(); findDomainIndex(domains, host) >= 0 {
			e := domains[findDomainIndex(domains, host)]
			cur = &e
		}
		key := webAccessFieldChange(cur, d)
		if key == "" && cur != nil && cur.SSL.ClientCA != "" && d.SSL.ClientCA == "" && rawNestedHas(raw, "ssl", "client_ca") {
			key = "ssl" // removing the CA is a change as well (F73849)
		}
		if key != "" {
			h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (forbidden field: "+key+")", false)
			jsonError(w, "forbidden: cannot update field "+key, http.StatusForbidden)
			return
		}
		if alias := h.unassignedAlias(user, host, cur, h.deps.ConfigDomains(), d.Aliases, redirectAliases); alias != "" {
			h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (forbidden alias: "+alias+")", false)
			jsonError(w, "forbidden: cannot attach hostname "+alias+" (not assigned to you)", http.StatusForbidden)
			return
		}
	}

	hasSSLForce := false
	// Keys match case-insensitively, as encoding/json fills the struct (F2350).
	for k, rawSSL := range raw {
		if !strings.EqualFold(k, "ssl") {
			continue
		}
		var sslRaw map[string]json.RawMessage
		if err := json.Unmarshal(rawSSL, &sslRaw); err == nil && rawHas(sslRaw, "force_ssl") {
			hasSSLForce = true
		}
	}

	clearsIP := false
	for k, v := range raw {
		if strings.EqualFold(k, "ip") && string(v) == `""` {
			clearsIP = true
		}
	}

	patchFields := config.DomainPatchFields{
		HasAliases:      rawHas(raw, "aliases"),
		HasLocations:    rawHas(raw, "locations"),
		HasBasicAuth:    rawHas(raw, "basic_auth"),
		HasSecurity:     rawHas(raw, "security"),
		HasCache:        rawHas(raw, "cache"),
		HasBrowserCache: rawHas(raw, "browser_cache"),
		HasCompression:  rawHas(raw, "compression"),
		HasHtaccess:     rawHas(raw, "htaccess"),
		HasSSL:          rawHas(raw, "ssl"),
		HasSSLForce:     hasSSLForce,
		HasResources:    rawHas(raw, "resources"),
		HasCanonical:    rawHas(raw, "canonical_host"),

		HasRewrites:          rawHas(raw, "rewrites"),
		HasHeaders:           rawHas(raw, "headers"),
		HasErrorPages:        rawHas(raw, "error_pages"),
		HasTryFiles:          rawHas(raw, "try_files"),
		HasSPAMode:           rawHas(raw, "spa_mode"),
		HasIndexFiles:        rawHas(raw, "index_files"),
		HasDirectoryListing:  rawHas(raw, "directory_listing"),
		HasImageOptimization: rawHas(raw, "image_optimization"),
		HasCORS:              rawHas(raw, "cors"),
		HasBandwidth:         rawHas(raw, "bandwidth"),
		HasMaintenance:       rawHas(raw, "maintenance"),
		HasSecurityHeaders:   rawHas(raw, "security_headers"),
		HasInternalAliases:   rawHas(raw, "internal_aliases"),
		HasWebhookSecret:     rawHas(raw, "webhook_secret"),
		HasAccessLog:         rawHas(raw, "access_log"),

		HasPHPEnv:        rawNestedHas(raw, "php", "env"),
		HasPHPIndexFiles: rawNestedHas(raw, "php", "index_files"),
		HasAppEnv:        rawNestedHas(raw, "app", "env"),
		HasPHPMaxUpload:  rawNestedHas(raw, "php", "max_upload"),
		HasPHPTimeout:    rawNestedHas(raw, "php", "timeout"),
		HasSSLClientCA:   rawNestedHas(raw, "ssl", "client_ca"),
		HasSSLClientAuth: rawNestedHas(raw, "ssl", "client_auth"),
	}

	// Capture webRoot before LockConfig to avoid a deadlock: WebRoot() acquires
	// configMu as RLock and cannot be called while configMu is write-locked.
	webRoot := h.deps.WebRoot()
	if webRoot == "" {
		webRoot = "/var/www"
	}

	h.deps.LockConfig()
	cfg := h.deps.ConfigPtr()
	found := false
	var replaced []string
	var oldHost, oldType string
	updateIndex := findDomainIndex(cfg.Domains, host)
	for i, existing := range cfg.Domains {
		if i == updateIndex {
			oldHost = existing.Host
			oldType = existing.Type
			if err := overlayPartialBlocks(&d, &patchFields, existing, raw); err != nil {
				h.deps.UnlockConfig()
				jsonError(w, "invalid JSON", http.StatusBadRequest)
				return
			}
			merged := config.MergeDomain(existing, d, patchFields, replaceMode)
			// MergeDomain keeps the address when the patch has none; "" sent
			// explicitly goes back to the shared addresses (F73081).
			if clearsIP {
				merged.IP = ""
			}
			domainutil.NormalizeDomainHostnames(&merged)
			// Redirect domains cannot have aliases
			if merged.Type == string(config.DomainTypeRedirect) {
				if len(redirectAliases) > 0 {
					h.deps.UnlockConfig()
					h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (redirect aliases rejected)", false)
					jsonError(w, "redirect domains cannot have aliases; create separate redirect domains instead", http.StatusBadRequest)
					return
				}
				if len(merged.Aliases) > 0 {
					merged.Aliases = nil
				}
			}
			if merged.Host != host && !domainutil.IsValidHostname(merged.Host) {
				h.deps.UnlockConfig()
				jsonError(w, "invalid hostname", http.StatusBadRequest)
				return
			}
			// Check duplicate on rename
			if merged.Host != host {
				// Reseller rename permission check
				if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
					if !h.deps.CanManageDomain(user, merged.Host) {
						h.deps.UnlockConfig()
						h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (forbidden rename)", false)
						jsonError(w, "forbidden: cannot rename to this domain", http.StatusForbidden)
						return
					}
				}
				for j := range cfg.Domains {
					if j == i {
						continue
					}
					conflict := domainutil.SameHostname(cfg.Domains[j].Host, merged.Host)
					for _, alias := range cfg.Domains[j].Aliases {
						if domainutil.SameHostname(alias, merged.Host) {
							conflict = true
						}
					}
					if conflict {
						h.deps.UnlockConfig()
						h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (duplicate rename)", false)
						jsonError(w, "domain already exists", http.StatusConflict)
						return
					}
				}
			}
			// Judge the whole merged domain, not a partial one: a patch that
			// sets type proxy/redirect, or client_auth, must leave a domain the
			// next start accepts (F16800).
			if err := config.ValidateMergedDomain(&merged, &existing); err != nil {
				h.deps.UnlockConfig()
				h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (merged domain invalid)", false)
				jsonError(w, "validation failed: "+err.Error(), http.StatusBadRequest)
				return
			}
			// Web-root containment: prevent an update from escaping WebRoot.
			// Add calls validateDomainConfig (which checks this), but Update only
			// calls ValidateDomainPartial (which skips it). Without this guard,
			// a domain created at /var/www/example/public_html could have its
			// root expanded to /etc or /root on update.
			if merged.Root != "" && merged.Type != "redirect" {
				if !pathsafe.IsWithinBase(webRoot, merged.Root) || !pathsafe.IsWithinBaseResolved(webRoot, merged.Root) {
					h.deps.UnlockConfig()
					h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (root outside web root)", false)
					jsonError(w, fmt.Sprintf("root path must be under %s (got %s)", webRoot, merged.Root), http.StatusBadRequest)
					return
				}
			}
			if err := manualCertFileError(&merged, &cfg.Domains[i]); err != nil {
				h.deps.UnlockConfig()
				jsonError(w, "validation failed: "+err.Error(), http.StatusBadRequest)
				return
			}
			for _, alias := range redirectAliases {
				if conflict := domainutil.FindDomainHostnameConflictAllowingRedirect(cfg.Domains, i, alias, merged.Host); conflict != "" {
					h.deps.UnlockConfig()
					h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (duplicate redirect alias)", false)
					jsonError(w, fmt.Sprintf("alias %q is already configured on %s", alias, conflict), http.StatusConflict)
					return
				}
			}
			cfg.Domains[i] = merged
			replaced = implicitWWWRedirectHosts(cfg.Domains, merged.Host, i)
			domainutil.RemoveImplicitWWWRedirectDomains(&cfg.Domains, merged.Host, i)
			if len(redirectAliases) > 0 {
				// The removal above shifts the records after it, so the edited
				// domain's index is looked up again (F59600).
				domainutil.UpsertCanonicalRedirectAliasDomains(&cfg.Domains, findDomainIndex(cfg.Domains, merged.Host), redirectAliases, merged.Host, aliasOpts.redirectCode, aliasOpts.preservePath)
			}
			if !domainutil.SameHostname(oldHost, merged.Host) {
				retargetRedirectAliases(cfg.Domains, oldHost, merged.Host)
			}
			d = merged
			found = true
			break
		}
	}
	h.deps.UnlockConfig()

	if !found {
		h.deps.RecordAudit(r, "domain.update", "domain: "+host+" (not found)", false)
		jsonError(w, "domain not found", http.StatusNotFound)
		return
	}
	for _, rh := range replaced {
		h.deps.RemoveDomainFile(rh)
	}

	// Before the change is applied, which drops what is kept under the old name:
	// a PHP worker started under the new one applies it already (F73846).
	h.carryStats(oldHost, d.Host)
	h.followPHP(&d, oldHost, oldType)
	perr := h.notifyChange()
	// The domain is now saved under its new host; the file under the old one
	// would bring the old site back at the next start (F64100). It goes only
	// once the new file is written, so a failed save loses nothing.
	if perr == nil && !strings.EqualFold(oldHost, d.Host) {
		h.deps.RemoveDomainFile(oldHost)
	}
	if perr == nil {
		h.moveHostLabels(oldHost, d.Host)
	}
	h.deps.RecordAudit(r, "domain.update", persistDetail("domain: "+host, perr), perr == nil)
	h.deps.WebhookFire(webhook.EventDomainUpdate, map[string]any{"host": d.Host, "type": d.Type, "root": d.Root})
	if perr != nil {
		jsonError(w, "domain updated but could not be persisted: "+perr.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, d)
}

// followPHP moves, starts or stops the PHP worker of the saved domain d after an
// edit that changed its host from oldHost or its type from oldType, and puts the
// worker's address into d and the live configuration. It reports whether it
// changed the configuration.
func (h *Handler) followPHP(d *config.Domain, oldHost, oldType string) bool {
	changed := false
	// The PHP worker, its overrides and cgroup are keyed by host: after a
	// rename they stayed under the old one, so deleting the renamed domain
	// stopped nothing and the worker outlived it (F65100).
	if d.Type == "php" && !strings.EqualFold(oldHost, d.Host) {
		if addr := h.movePHPAssignment(oldHost, d.Host, d.Root); addr != "" {
			h.deps.LockConfig()
			cfg := h.deps.ConfigPtr()
			if i := findDomainIndex(cfg.Domains, d.Host); i >= 0 && cfg.Domains[i].Host == d.Host {
				cfg.Domains[i].PHP.FPMAddress = addr
				d.PHP.FPMAddress = addr
				changed = true
			}
			h.deps.UnlockConfig()
		}
	}

	// The edit form can change the type. A domain made php gets a worker as
	// Add gives one; one that is no longer php loses its worker as Delete
	// drops it (F51100). Both were left to the next start (F72501, F72502).
	if d.Type == "php" && oldType != "php" {
		if h.assignPHP(d) {
			h.deps.LockConfig()
			cfg := h.deps.ConfigPtr()
			if i := findDomainIndex(cfg.Domains, d.Host); i >= 0 && cfg.Domains[i].Host == d.Host {
				cfg.Domains[i].PHP.FPMAddress = d.PHP.FPMAddress
				cfg.Domains[i].PHP.Version = d.PHP.Version
				changed = true
			}
			h.deps.UnlockConfig()
		}
	} else if oldType == "php" && d.Type != "php" {
		if mgr := h.deps.PHPManager(); mgr != nil {
			_ = mgr.StopDomain(oldHost)
			mgr.UnassignDomain(oldHost)
		}
	}
	return changed
}

// carryStats keeps the bandwidth usage (F73804) and the visitor statistics
// (F73841) of a site renamed from oldHost to newHost. undo is for a rename that is refused afterwards.
func (h *Handler) carryStats(oldHost, newHost string) (undo func()) {
	if b, ok := h.deps.(interface{ CarryStats(from, to string) func() }); ok {
		return b.CarryStats(oldHost, newHost)
	}
	return func() {}
}

// moveHostLabels re-labels what is stored under a site's hostname outside the
// configuration, once a rename from oldHost to newHost is saved.
func (h *Handler) moveHostLabels(oldHost, newHost string) {
	if oldHost == newHost {
		return
	}
	// Cron jobs and their history are labelled with the host: after a rename
	// they kept the old one, so deleting the renamed domain with cleanup left
	// them running (F65401).
	if err := cronjob.RenameDomain(oldHost, newHost); err != nil {
		h.deps.LogWarn("cron jobs not moved to renamed domain", "from", oldHost, "to", newHost, "error", err)
	}
	if mon := h.deps.CronMonitor(); mon != nil {
		mon.RenameDomain(oldHost, newHost)
	}
	// The users the site is assigned to keep it under its new name; they
	// lost it when an admin renamed it (F73505).
	if u, ok := h.deps.(interface{ RenameUserDomain(from, to string) error }); ok {
		if err := u.RenameUserDomain(oldHost, newHost); err != nil {
			h.deps.LogWarn("user assignments not moved to renamed domain", "from", oldHost, "to", newHost, "error", err)
		}
	}
	// So does the software the site belongs to (F73611).
	if sw, ok := h.deps.(interface{ RenameSoftwareDomain(from, to string) error }); ok {
		if err := sw.RenameSoftwareDomain(oldHost, newHost); err != nil {
			h.deps.LogWarn("software not moved to renamed domain", "from", oldHost, "to", newHost, "error", err)
		}
	}
}

// followRawEdit does for a domain saved in the raw editor what Update does after
// a rename or a change of type (F73570). prev is the domain as it was.
func (h *Handler) followRawEdit(prev config.Domain, host string) error {
	domains := h.deps.ConfigDomains()
	i := findDomainIndex(domains, host)
	if i < 0 || prev.Host == domains[i].Host && prev.Type == domains[i].Type {
		return nil
	}
	d := domains[i]
	oldType := prev.Type
	if d.Type == "php" && d.PHP.FPMAddress != "" {
		oldType = "php" // an address written in the file is the operator's choice
	}
	changed := h.followPHP(&d, prev.Host, oldType)
	if !domainutil.SameHostname(prev.Host, d.Host) {
		h.deps.LockConfig()
		changed = retargetRedirectAliases(h.deps.ConfigPtr().Domains, prev.Host, d.Host) || changed
		h.deps.UnlockConfig()
	}
	h.moveHostLabels(prev.Host, d.Host)
	if changed {
		return h.notifyChange()
	}
	return nil
}

// assignPHP gives the php domain d a worker and sets d.PHP.FPMAddress and
// d.PHP.Version (F72101) to it. It reports false when none was assigned.
func (h *Handler) assignPHP(d *config.Domain) bool {
	mgr := h.deps.PHPManager()
	if mgr == nil {
		return false
	}
	phpStatus := mgr.Status()
	if len(phpStatus) == 0 {
		_ = mgr.Detect()
		phpStatus = mgr.Status()
	}
	if len(phpStatus) == 0 {
		return false
	}
	// AssignDomain refuses a disabled version, which left the site without
	// PHP although another version was enabled (F73503).
	version := ""
	for _, st := range phpStatus {
		if st.Disabled {
			continue
		}
		if version == "" {
			version = st.Version
		}
		if strings.Contains(st.SAPI, "fpm") && st.Running {
			version = st.Version
			break
		}
	}
	// The FPM address picked in Add Domain names an engine: assign
	// that one. It was overwritten with the first running FPM, so a
	// site meant for 8.5 landed on 8.4 (#140). An address that is no
	// detected engine (the templates' 127.0.0.1:9000 placeholder)
	// keeps the automatic choice.
	if v := versionForRequestedFPM(d.PHP.FPMAddress, phpStatus); v != "" {
		version = v
	}
	mgr.SetDomainPool(d.Host, d.PHP.Pool == config.PHPPoolDedicated)
	inst, err := mgr.AssignDomainWithRoot(d.Host, version, d.Root)
	if err != nil {
		return false
	}
	d.PHP.FPMAddress = inst.ListenAddr
	// A worker UWAS starts listens on a port that names no version; without
	// php.version the next start put the site on the first detected one
	// (F72500).
	d.PHP.Version = version
	if err := mgr.StartDomain(d.Host); err != nil {
		h.deps.LogWarn("PHP auto-start failed", "domain", d.Host, "error", err)
	}
	return true
}

// movePHPAssignment re-keys a renamed domain's PHP assignment from oldHost to
// newHost and returns the new pool address, or "" when there was nothing to
// move or the new host could not take it over. On failure the old assignment
// is left alone, so the running site keeps its worker.
func (h *Handler) movePHPAssignment(oldHost, newHost, root string) string {
	mgr := h.deps.PHPManager()
	if mgr == nil {
		return ""
	}
	var old *phpmanager.DomainPHP
	for _, inst := range mgr.GetDomainInstances() {
		if inst.Domain == oldHost {
			old = &inst
			break
		}
	}
	if old == nil {
		return ""
	}
	mgr.SetDomainPool(newHost, mgr.DomainPoolDedicated(oldHost))
	inst, err := mgr.AssignDomainWithRoot(newHost, old.Version, root)
	if err != nil {
		h.deps.LogWarn("PHP assignment not moved to renamed domain", "from", oldHost, "to", newHost, "error", err)
		return ""
	}
	for k, v := range old.ConfigOverrides {
		if err := mgr.SetDomainConfig(newHost, k, v); err != nil {
			h.deps.LogWarn("php.ini override not moved to renamed domain", "domain", newHost, "key", k, "error", err)
		}
	}
	if old.Running {
		if err := mgr.StartDomain(newHost); err != nil {
			mgr.UnassignDomain(newHost)
			h.deps.LogWarn("PHP assignment not moved to renamed domain", "from", oldHost, "to", newHost, "error", err)
			return ""
		}
	}
	_ = mgr.StopDomain(oldHost)
	mgr.UnassignDomain(oldHost)
	if addr := mgr.RunningAddrForDomain(newHost); addr != "" {
		return addr
	}
	return inst.ListenAddr
}

// retargetRedirectAliases points the redirect aliases of a renamed site at its
// new host. They went on redirecting to the old one, which nothing answers any
// more (F73504). A target with a path is not an alias and is left alone. It
// reports whether there was one.
func retargetRedirectAliases(domains []config.Domain, oldHost, newHost string) (changed bool) {
	for i, d := range domains {
		if domainutil.IsCanonicalRedirectAliasDomain(d, d.Host, oldHost) {
			domains[i].Redirect.Target = "https://" + domainutil.CanonicalDomainHostname(newHost)
			changed = true
		}
	}
	return changed
}

// implicitWWWRedirectHosts returns the hosts of the implicit www redirect
// domains for targetHost that RemoveImplicitWWWRedirectDomains would drop.
func implicitWWWRedirectHosts(domains []config.Domain, targetHost string, skipIndex int) []string {
	wwwHost := domainutil.ImplicitWWWHostname(targetHost)
	var hosts []string
	for i, d := range domains {
		if i != skipIndex && wwwHost != "" && domainutil.IsCanonicalRedirectAliasDomain(d, wwwHost, targetHost) {
			hosts = append(hosts, d.Host)
		}
	}
	return hosts
}

// aliasOptions holds alias redirect/canonical configuration parsed from request body.
type aliasOptions struct {
	redirect         bool
	redirectCode     int
	preservePath     bool
	canonicalHost    string
	canonicalHostSet bool
}

// aliasOptionKeys are body keys parseAliasOptions reads; they are request
// options, not config.Domain fields.
var aliasOptionKeys = []string{"alias_mode", "alias_redirect_code", "alias_preserve_path"}

// decodeDomainBody fills d from a create or update body and refuses a key that
// config.Domain has no field for. json.Unmarshal drops such a key silently, so
// a misspelled "securtiy" or "security.blocked_path" was answered 200 while
// nothing changed and the operator believed the protection was set (F13701).
// Keys still match case-insensitively, as encoding/json fills the struct.
func decodeDomainBody(body []byte, d *config.Domain) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return fmt.Errorf("invalid JSON")
	}
	for k := range raw {
		for _, opt := range aliasOptionKeys {
			if strings.EqualFold(k, opt) {
				delete(raw, k)
				break
			}
		}
	}
	fields, err := json.Marshal(raw)
	if err != nil {
		return fmt.Errorf("invalid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(fields))
	dec.DisallowUnknownFields()
	if err := dec.Decode(d); err != nil {
		if strings.HasPrefix(err.Error(), "json: unknown field") {
			return fmt.Errorf("invalid domain field: %s", strings.TrimPrefix(err.Error(), "json: "))
		}
		return fmt.Errorf("invalid JSON")
	}
	return nil
}

// decodeYAMLStrict parses YAML into out and refuses keys out has no field for.
// An empty document is accepted, as yaml.Unmarshal accepts it.
func decodeYAMLStrict(data []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func parseAliasOptions(body []byte) (aliasOptions, error) {
	var raw struct {
		AliasMode         string `json:"alias_mode,omitempty"`
		AliasRedirectCode int    `json:"alias_redirect_code,omitempty"`
		AliasPreservePath *bool  `json:"alias_preserve_path,omitempty"`
		CanonicalHost     string `json:"canonical_host,omitempty"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return aliasOptions{}, fmt.Errorf("invalid JSON")
	}
	mode := strings.ToLower(strings.TrimSpace(raw.AliasMode))
	opts := aliasOptions{preservePath: true}
	if raw.AliasPreservePath != nil {
		opts.preservePath = *raw.AliasPreservePath
	}
	if raw.CanonicalHost != "" {
		opts.canonicalHostSet = true
		ch, err := domainutil.NormalizeRequestedCanonicalHost(raw.CanonicalHost)
		if err != nil {
			return aliasOptions{}, err
		}
		opts.canonicalHost = ch
	}
	switch mode {
	case "", "alias", "redirect":
	default:
		return aliasOptions{}, fmt.Errorf("alias_mode must be redirect")
	}
	opts.redirect = true
	opts.redirectCode = raw.AliasRedirectCode
	if opts.redirectCode == 0 {
		opts.redirectCode = http.StatusMovedPermanently
	}
	if opts.redirectCode != http.StatusMovedPermanently && opts.redirectCode != http.StatusFound {
		return aliasOptions{}, fmt.Errorf("alias_redirect_code must be 301 or 302")
	}
	return opts, nil
}

// findDomainIndex returns the index of the record for host, or -1. Host
// comparison ignores a leading "www.", so a legacy or migrated redirect record
// "www.example.test" shares its key with the site "example.test"; the record
// spelled exactly as asked wins, so that record never shadows the site when it
// happens to come first (F59601).
func findDomainIndex(domains []config.Domain, host string) int {
	key := domainutil.CanonicalDomainHostname(host)
	fallback := -1
	for i, d := range domains {
		if domainutil.CanonicalDomainHostname(d.Host) != key {
			continue
		}
		if domainutil.NormalizeDomainHostname(d.Host) == key {
			return i
		}
		if fallback < 0 {
			fallback = i
		}
	}
	return fallback
}

func (h *Handler) domainTypeForHost(host string) string {
	domains := h.deps.ConfigDomains()
	if i := findDomainIndex(domains, host); i >= 0 {
		return domains[i].Type
	}
	return ""
}

// rawNestedHas reports whether the object under parent carries child, matching
// both keys case-insensitively like rawHas.
func rawNestedHas(raw map[string]json.RawMessage, parent, child string) bool {
	for k, v := range raw {
		if !strings.EqualFold(k, parent) {
			continue
		}
		var sub map[string]json.RawMessage
		if json.Unmarshal(v, &sub) == nil && rawHas(sub, child) {
			return true
		}
	}
	return false
}

// overlayPartialBlocks completes a proxy or redirect block of the request that
// leaves out the upstreams or the target with what the domain has: the merge
// ignored such a block, and the update was answered 200 (F73840). A block that
// names them still replaces the stored one.
func overlayPartialBlocks(d *config.Domain, fields *config.DomainPatchFields, cur config.Domain, raw map[string]json.RawMessage) (err error) {
	for k, v := range raw {
		switch {
		case strings.EqualFold(k, "proxy"):
			fields.HasProxy = true
			if !rawNestedHas(raw, "proxy", "upstreams") {
				d.Proxy, err = config.OverlayBlock(cur.Proxy, v)
			}
		case strings.EqualFold(k, "redirect"):
			fields.HasRedirect = true
			if !rawNestedHas(raw, "redirect", "target") {
				d.Redirect, err = config.OverlayBlock(cur.Redirect, v)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// rawHas reports whether the request body carries key. encoding/json matches
// object keys case-insensitively when it fills config.Domain, so the lookup
// must too: an exact match let {"Root": ...} reach the struct past the
// non-admin field guard (F2290).
func rawHas(raw map[string]json.RawMessage, key string) bool {
	if _, ok := raw[key]; ok {
		return true
	}
	for k := range raw {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

func (h *Handler) Detail(w http.ResponseWriter, r *http.Request) {
	host := domainutil.CanonicalDomainHostname(r.PathValue("host"))
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		if !h.deps.CanManageDomain(user, host) {
			jsonError(w, "forbidden: cannot view this domain", http.StatusForbidden)
			return
		}
	}
	if domains := h.deps.ConfigDomains(); findDomainIndex(domains, host) >= 0 {
		out := domains[findDomainIndex(domains, host)]
		domainutil.NormalizeDomainHostnames(&out)
		out.Aliases = domainutil.PublicDomainAliases(out)
		jsonResponse(w, out)
		return
	}
	jsonError(w, "domain not found", http.StatusNotFound)
}

func (h *Handler) UnknownList(w http.ResponseWriter, r *http.Request) {
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		jsonError(w, "forbidden: admin access required", http.StatusForbidden)
		return
	}
	entries := h.deps.UnknownHostList()
	if entries == nil {
		entries = []any{}
	}
	jsonResponse(w, entries)
}

func (h *Handler) UnknownBlock(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		jsonError(w, "forbidden: admin access required", http.StatusForbidden)
		return
	}
	if !h.deps.UnknownHostAvailable() {
		jsonError(w, "tracker not available", http.StatusServiceUnavailable)
		return
	}
	h.deps.UnknownHostBlock(host)
	h.deps.RecordAudit(r, "unknown_domain.block", "host: "+host, true)
	jsonResponse(w, map[string]string{"status": "blocked", "host": host})
}

func (h *Handler) UnknownUnblock(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		jsonError(w, "forbidden: admin access required", http.StatusForbidden)
		return
	}
	if !h.deps.UnknownHostAvailable() {
		jsonError(w, "tracker not available", http.StatusServiceUnavailable)
		return
	}
	h.deps.UnknownHostUnblock(host)
	h.deps.RecordAudit(r, "unknown_domain.unblock", "host: "+host, true)
	jsonResponse(w, map[string]string{"status": "unblocked", "host": host})
}

func (h *Handler) UnknownDismiss(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		jsonError(w, "forbidden: admin access required", http.StatusForbidden)
		return
	}
	if !h.deps.UnknownHostAvailable() {
		jsonError(w, "tracker not available", http.StatusServiceUnavailable)
		return
	}
	h.deps.UnknownHostDismiss(host)
	h.deps.RecordAudit(r, "unknown_domain.dismiss", "host: "+host, true)
	jsonResponse(w, map[string]string{"status": "dismissed", "host": host})
}

func (h *Handler) UnknownAlias(w http.ResponseWriter, r *http.Request) {
	host := domainutil.NormalizeDomainHostname(r.PathValue("host"))
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		h.deps.RecordAudit(r, "unknown_domain.alias", "host: "+host+" (forbidden)", false)
		jsonError(w, "forbidden: admin access required", http.StatusForbidden)
		return
	}

	var req struct {
		Domain       string `json:"domain"`
		Mode         string `json:"mode,omitempty"`
		RedirectCode int    `json:"redirect_code,omitempty"`
		PreservePath *bool  `json:"preserve_path,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	target := domainutil.CanonicalDomainHostname(req.Domain)
	if target == "" {
		jsonError(w, "domain is required", http.StatusBadRequest)
		return
	}

	redirectCode := req.RedirectCode
	if redirectCode == 0 {
		redirectCode = http.StatusMovedPermanently
	}
	// The codes config validation accepts for redirect.status: any other was
	// saved and the next start refused to load the config (F72780).
	switch redirectCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		jsonError(w, "redirect_code must be 301, 302, 307 or 308", http.StatusBadRequest)
		return
	}

	h.deps.LockConfig()
	cfg := h.deps.ConfigPtr()
	// findDomainIndex, not the first canonical match: a "www." redirect record
	// listed before the site would stand in for it (F60600).
	targetIndex := findDomainIndex(cfg.Domains, target)
	if targetIndex == -1 {
		h.deps.UnlockConfig()
		jsonError(w, "target domain not found", http.StatusNotFound)
		return
	}

	// Check same-site www BEFORE conflict check
	if domainutil.CanonicalDomainHostname(host) == domainutil.CanonicalDomainHostname(cfg.Domains[targetIndex].Host) {
		// Remove host from target's aliases if present (same-site www)
		cfg.Domains[targetIndex].Aliases = domainutil.RemoveDomainAlias(cfg.Domains[targetIndex].Aliases, host)
		h.deps.UnlockConfig()
		h.deps.UnknownHostUnblock(host)
		h.deps.UnknownHostDismiss(host)
		if perr := h.notifyChange(); perr != nil {
			jsonError(w, "alias change applied but could not be persisted: "+perr.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]string{"status": "already_primary", "host": host, "domain": target})
		return
	}

	// An alias comes from request data (the unknown-host path segment): hold it
	// to the syntax Add applies to a host, or the config holds a name no client
	// can send.
	if !domainutil.IsValidHostname(host) {
		h.deps.UnlockConfig()
		jsonError(w, "invalid hostname", http.StatusBadRequest)
		return
	}

	// Check for conflict with another domain's host or alias; a redirect alias
	// already pointing at the target (same-site www) is allowed. Hosts alone
	// were compared, so a hostname another domain owns as an alias got a second
	// owner that config.Load rejects on the next start (F12801).
	if domainutil.FindDomainHostnameConflictAllowingRedirect(cfg.Domains, targetIndex, host, cfg.Domains[targetIndex].Host) != "" {
		h.deps.UnlockConfig()
		jsonError(w, fmt.Sprintf("hostname %q is already configured", host), http.StatusConflict)
		return
	}

	preservePath := true
	if req.PreservePath != nil {
		preservePath = *req.PreservePath
	}

	// Check if host is the www variant of target — if so, remove alias
	// from target domain and just unblock/dismiss.
	if domainutil.CanonicalDomainHostname(host) == domainutil.CanonicalDomainHostname(target) ||
		domainutil.ImplicitWWWHostname(domainutil.CanonicalDomainHostname(target)) == host {
		// Remove host from target's aliases (it's same-site)
		cfg.Domains[targetIndex].Aliases = domainutil.RemoveDomainAlias(cfg.Domains[targetIndex].Aliases, host)
		h.deps.UnlockConfig()
		h.deps.UnknownHostUnblock(host)
		h.deps.UnknownHostDismiss(host)
		if perr := h.notifyChange(); perr != nil {
			jsonError(w, "alias change applied but could not be persisted: "+perr.Error(), http.StatusInternalServerError)
			return
		}
		jsonResponse(w, map[string]string{"status": "already_primary", "host": host, "domain": target})
		return
	}

	redirectDomain := domainutil.NewCanonicalRedirectAliasDomain(host, cfg.Domains[targetIndex].Host, redirectCode, preservePath)
	cfg.Domains = append(cfg.Domains, redirectDomain)
	h.deps.UnlockConfig()

	h.deps.UnknownHostUnblock(host)
	h.deps.UnknownHostDismiss(host)
	perr := h.notifyChange()
	h.deps.RecordAudit(r, "unknown_domain.alias_redirect", persistDetail(fmt.Sprintf("host: %s -> %s (%d)", host, target, redirectCode), perr), perr == nil)
	if perr != nil {
		jsonError(w, "redirect applied but could not be persisted: "+perr.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{"status": "redirect", "host": host, "domain": target, "redirect_code": redirectCode})
}

func (h *Handler) RawGet(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		if !h.deps.CanManageDomain(user, host) {
			jsonError(w, "forbidden", http.StatusForbidden)
			return
		}
	}
	path, err := h.deps.DomainFilePath(host)
	if err == nil {
		data, err := os.ReadFile(path)
		if err == nil {
			jsonResponse(w, map[string]string{"content": string(data)})
			return
		}
	}
	for _, d := range h.deps.ConfigDomains() {
		if d.Host == host {
			data, err := yaml.Marshal(&d)
			if err != nil {
				jsonError(w, "failed to marshal", http.StatusInternalServerError)
				return
			}
			jsonResponse(w, map[string]string{"content": string(data)})
			return
		}
	}
	jsonError(w, "domain not found", http.StatusNotFound)
}

// ErrIncludedList is wrapped by DomainFilePath for a domain that is one entry
// of an include: file listing several. The panel never splits such a file, so
// the domain has no file the raw editor could write.
var ErrIncludedList = errors.New("lists several domains; edit that file, or change the domain with the form")

func (h *Handler) RawPut(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequirePermission(w, r, auth.PermDomainUpdate) {
		return
	}
	host := r.PathValue("host")
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		if !h.deps.CanManageDomain(user, host) {
			jsonError(w, "forbidden", http.StatusForbidden)
			return
		}
	}
	path, err := h.deps.DomainFilePath(host)
	if errors.Is(err, ErrIncludedList) {
		h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+": "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	data := []byte(req.Content)
	var probe config.Domain
	// Strict, like the whole-config editor: an unknown key would be saved and
	// reloaded as if applied (F13702).
	if err := decodeYAMLStrict(data, &probe); err != nil {
		jsonError(w, "invalid YAML: "+err.Error(), http.StatusBadRequest)
		return
	}
	// The raw editor must not bypass the guards Update enforces: non-admins
	// keep the privilege-sensitive fields and may only rename to a domain they
	// manage, and no one may point root outside web_root.
	if user, ok := h.deps.UserFromContext(r); ok && user.Role != auth.RoleAdmin {
		var cur *config.Domain
		// findDomainIndex, not the first canonical match: a "www." redirect record
		// listed before the site would stand in for it (F60000).
		if domains := h.deps.ConfigDomains(); findDomainIndex(domains, host) >= 0 {
			dd := domains[findDomainIndex(domains, host)]
			cur = &dd
		}
		if cur == nil {
			h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (not found)", false)
			jsonError(w, "domain not found", http.StatusNotFound)
			return
		}
		nextHost := domainutil.NormalizeDomainHostname(probe.Host)
		if domainutil.CanonicalDomainHostname(nextHost) != domainutil.CanonicalDomainHostname(cur.Host) && !h.deps.CanManageDomain(user, nextHost) {
			h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (forbidden rename)", false)
			jsonError(w, "forbidden: cannot rename to this domain", http.StatusForbidden)
			return
		}
		if key := rawPutForbiddenChange(*cur, probe); key != "" {
			h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (forbidden field: "+key+")", false)
			jsonError(w, "forbidden: cannot update field "+key, http.StatusForbidden)
			return
		}
		if key := webAccessFieldChange(cur, probe); key != "" {
			h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (forbidden field: "+key+")", false)
			jsonError(w, "forbidden: cannot update field "+key, http.StatusForbidden)
			return
		}
		if alias := h.unassignedAlias(user, cur.Host, cur, h.deps.ConfigDomains(), probe.Aliases); alias != "" {
			h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (forbidden alias: "+alias+")", false)
			jsonError(w, "forbidden: cannot attach hostname "+alias+" (not assigned to you)", http.StatusForbidden)
			return
		}
		// The loader validation below accepts an operator-written
		// php.env.PHP_ADMIN_VALUE; Update never does, and neither may a non-admin
		// here (F12000).
		if err := config.ValidatePHPEnv(&probe); err != nil {
			h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (forbidden php.env)", false)
			jsonError(w, "validation failed: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	webRoot := h.deps.WebRoot()
	if webRoot == "" {
		webRoot = "/var/www"
	}
	if probe.Root != "" && probe.Type != "redirect" {
		if !pathsafe.IsWithinBase(webRoot, probe.Root) || !pathsafe.IsWithinBaseResolved(webRoot, probe.Root) {
			h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (root outside web root)", false)
			jsonError(w, fmt.Sprintf("root path must be under %s (got %s)", webRoot, probe.Root), http.StatusBadRequest)
			return
		}
	}
	// A rename is held to the syntax Add and Update apply; an unchanged host is
	// left alone, as the loader accepts hosts IsValidHostname refuses.
	if next := domainutil.NormalizeDomainHostname(probe.Host); next != "" &&
		domainutil.CanonicalDomainHostname(next) != domainutil.CanonicalDomainHostname(host) && !domainutil.IsValidHostname(next) {
		jsonError(w, "invalid hostname", http.StatusBadRequest)
		return
	}
	tmpCfg := config.Config{
		Global:  config.GlobalConfig{LogLevel: "info", LogFormat: "json", Admin: config.AdminConfig{Listen: "127.0.0.1:9443"}, WebRoot: "/var/www"},
		Domains: []config.Domain{probe},
	}
	if err := config.ValidateWithDefaults(&tmpCfg); err != nil {
		jsonError(w, "validation failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	// The validation above sees this one domain. A host or alias another domain
	// already owns would only be refused by Reload, after the file is on disk and
	// with a 500; a crash before the restore would leave a config the next start
	// refuses to load (F12800). Refuse it here, as Add and Update do.
	if conflict := rawPutConflict(h.deps.ConfigDomains(), host, probe); conflict != "" {
		h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (duplicate hostname "+conflict+")", false)
		jsonError(w, fmt.Sprintf("hostname %q is already configured on another domain", conflict), http.StatusConflict)
		return
	}
	// A domain defined in uwas.yaml or in a domains.d file listing several has no
	// file of its own yet. Writing one next to that definition made the reload
	// see the host twice and every save fail (F73222); storing the configuration
	// first gives each domain its own file, as any other panel change does.
	if _, statErr := os.Stat(path); os.IsNotExist(statErr) && h.isLiveHost(host) {
		if err := h.deps.PersistConfig(); err != nil {
			h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" ("+err.Error()+")", false)
			jsonError(w, "failed to save", http.StatusInternalServerError)
			return
		}
		if path, err = h.deps.DomainFilePath(host); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		jsonError(w, "failed to save", http.StatusInternalServerError)
		return
	}
	// Keep the previous file so a rejected reload can be undone; otherwise the
	// next start would load the config the running server just refused.
	prev, prevErr := os.ReadFile(path)
	if prevErr != nil && !os.IsNotExist(prevErr) {
		jsonError(w, "failed to save", http.StatusInternalServerError)
		return
	}
	var before *config.Domain
	if domains := h.deps.ConfigDomains(); findDomainIndex(domains, host) >= 0 {
		before = &domains[findDomainIndex(domains, host)]
	}
	if err := h.deps.AtomicWriteFile(path, data, 0600); err != nil {
		jsonError(w, "failed to save", http.StatusInternalServerError)
		return
	}
	undoCarry := func() {}
	if before != nil {
		undoCarry = h.carryStats(before.Host, probe.Host)
	}
	if err := h.deps.Reload(); err != nil {
		undoCarry()
		var restoreErr error
		if prevErr == nil {
			restoreErr = h.deps.AtomicWriteFile(path, prev, 0600)
		} else {
			restoreErr = os.Remove(path)
		}
		if restoreErr != nil {
			h.deps.LogError("failed to restore domain file after reload failure", "path", path, "error", restoreErr)
			h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (reload failed, previous file not restored: "+err.Error()+")", false)
			jsonError(w, "domain saved but reload failed (restoring the previous file also failed): "+err.Error(), http.StatusInternalServerError)
			return
		}
		h.deps.RecordAudit(r, "domain.raw_update", "domain: "+host+" (reload failed: "+err.Error()+")", false)
		jsonError(w, "reload failed, previous domain file restored: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var followErr error
	if before != nil {
		followErr = h.followRawEdit(*before, probe.Host)
	}
	h.deps.RecordAudit(r, "domain.raw_update", persistDetail("domain: "+host, followErr), followErr == nil)
	h.deps.WebhookFire(webhook.EventDomainUpdate, map[string]any{"host": probe.Host, "type": probe.Type, "root": probe.Root})
	if followErr != nil {
		jsonError(w, "domain saved, but the settings that follow its new name or type could not be stored: "+followErr.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "saved"})
}

// isLiveHost reports whether the running configuration has a domain named host.
func (h *Handler) isLiveHost(host string) bool {
	for _, d := range h.deps.ConfigDomains() {
		if strings.EqualFold(d.Host, host) {
			return true
		}
	}
	return false
}

// dropUnchangedFields takes the type, address, proxy and redirect out of a
// non-admin's patch where they repeat what the domain already has: the panel's
// edit form sends them all, and Update refused them by name (F73354). Dropped,
// they cannot undo a change an admin makes meanwhile either.
func (h *Handler) dropUnchangedFields(host string, d *config.Domain, raw map[string]json.RawMessage) {
	domains := h.deps.ConfigDomains()
	i := findDomainIndex(domains, host)
	if i < 0 {
		return
	}
	cur := domains[i]
	drop := func(key string) {
		for k := range raw {
			if strings.EqualFold(k, key) {
				delete(raw, k)
			}
		}
	}
	same := func(a, b any) bool {
		x, errX := yaml.Marshal(a)
		y, errY := yaml.Marshal(b)
		return errX == nil && errY == nil && string(x) == string(y)
	}
	if d.Type == cur.Type {
		d.Type = ""
		drop("type")
	}
	if d.IP == cur.IP {
		d.IP = ""
		drop("ip")
	}
	if same(d.Proxy, cur.Proxy) {
		d.Proxy = config.ProxyConfig{}
		drop("proxy")
	}
	if same(d.Redirect, cur.Redirect) {
		d.Redirect = config.RedirectConfig{}
		drop("redirect")
	}
}

// webAccessFieldChange returns the first field in next that lets a domain
// reach files or hosts outside its own docroot and that cur (the stored
// domain, nil for a new one) does not already carry: locations[].root and
// locations[].proxy_pass serve any directory / reach any host as the server,
// and error_pages values are read relative to the root without containment.
// Non-admins may keep what an admin set but not introduce or edit them (F1420).
func webAccessFieldChange(cur *config.Domain, next config.Domain) string {
	have := map[[3]string]bool{}
	if cur != nil {
		for _, l := range cur.Locations {
			have[[3]string{l.Match, l.Root, l.ProxyPass}] = true
		}
	}
	for _, l := range next.Locations {
		if (l.Root != "" || l.ProxyPass != "") && !have[[3]string{l.Match, l.Root, l.ProxyPass}] {
			return "locations"
		}
	}
	// php.fpm_address points the domain at any FastCGI endpoint (a sibling
	// tenant's pool socket or an internal service); ssl.cert / key / client_ca
	// are file paths the server reads. PHP assignment and certificate upload
	// set these server-side, so a non-admin may keep a stored value but not
	// introduce or change one (F1510).
	var curPHP config.PHPConfig
	var curSSL config.SSLConfig
	if cur != nil {
		curPHP, curSSL = cur.PHP, cur.SSL
	}
	if next.PHP.FPMAddress != "" && next.PHP.FPMAddress != curPHP.FPMAddress {
		return "php.fpm_address"
	}
	if (next.SSL.Cert != "" && next.SSL.Cert != curSSL.Cert) ||
		(next.SSL.Key != "" && next.SSL.Key != curSSL.Key) ||
		(next.SSL.ClientCA != "" && next.SSL.ClientCA != curSSL.ClientCA) {
		return "ssl"
	}
	if len(next.ErrorPages) > 0 {
		var curPages map[int]string
		if cur != nil {
			curPages = cur.ErrorPages
		}
		a, errA := yaml.Marshal(curPages)
		b, errB := yaml.Marshal(next.ErrorPages)
		if errA != nil || errB != nil || string(a) != string(b) {
			return "error_pages"
		}
	}
	return ""
}

// unassignedAlias returns the first hostname in lists that a non-admin may not
// attach to a domain, or "". An alias is a hostname the site answers for (and
// gets a certificate for) just like its host, so it needs the same ownership
// the host does: a hostname the user is assigned, or a subdomain of one. Names
// the domain already carries (as an alias or as a redirect-alias domain) stay,
// so editing other fields of a domain an admin set up is not refused (F12200).
func (h *Handler) unassignedAlias(user *auth.User, selfHost string, cur *config.Domain, all []config.Domain, lists ...[]string) string {
	self := domainutil.CanonicalDomainHostname(selfHost)
	for _, list := range lists {
		for _, alias := range list {
			a := domainutil.CanonicalDomainHostname(alias)
			if a == "" || a == self {
				continue
			}
			if cur != nil {
				if domainutil.CanonicalDomainHostname(cur.Host) == a {
					continue
				}
				kept := false
				for _, ex := range cur.Aliases {
					if domainutil.CanonicalDomainHostname(ex) == a {
						kept = true
						break
					}
				}
				for _, d := range all {
					if domainutil.IsCanonicalRedirectAliasDomain(d, a, cur.Host) {
						kept = true
						break
					}
				}
				if kept {
					continue
				}
			}
			if h.deps.CanManageDomain(user, a) || h.deps.CanManageDomain(user, domainutil.NormalizeDomainHostname(alias)) {
				continue
			}
			scoped := false
			for _, assigned := range user.Domains {
				base := domainutil.CanonicalDomainHostname(assigned)
				if base != "" && strings.HasSuffix(a, "."+base) {
					scoped = true
					break
				}
			}
			if !scoped {
				return a
			}
		}
	}
	return ""
}

// addForbiddenField returns the first privilege-sensitive field a non-admin
// set on a new domain, or "". Update and RawPut already refuse these from
// non-admins; Add must too, or a reseller assigned a not-yet-created hostname
// could create it with root pointing at a sibling tenant's docroot (it still
// passes the under-web_root check), an access_log path written as the server
// user, or a webhook secret of its choosing (F1480). Only static/php sites at
// the default docroot are the reseller's to create.
func addForbiddenField(d config.Domain, webRoot string) string {
	switch d.Type {
	case "", string(config.DomainTypeStatic), string(config.DomainTypePHP):
	default:
		return "type"
	}
	if d.Root != "" && filepath.Clean(d.Root) != filepath.Join(webRoot, d.Host, "public_html") {
		return "root"
	}
	return rawPutForbiddenChange(config.Domain{Type: d.Type, Root: d.Root}, d)
}

// rawPutForbiddenChange returns the first privilege-sensitive field (the set
// Update refuses from non-admins) whose value differs between the current
// domain and the submitted raw YAML, or "" when none changed.
func rawPutForbiddenChange(cur, next config.Domain) string {
	fields := []struct {
		key  string
		a, b any
	}{
		{"root", cur.Root, next.Root},
		{"type", cur.Type, next.Type},
		{"proxy", cur.Proxy, next.Proxy},
		{"ip", cur.IP, next.IP},
		{"app", cur.App, next.App},
		{"redirect", cur.Redirect, next.Redirect},
		{"internal_aliases", cur.InternalAliases, next.InternalAliases},
		{"access_log", cur.AccessLog, next.AccessLog},
		{"webhook_secret", cur.WebhookSecret, next.WebhookSecret},
		{"php.max_response", cur.PHP.MaxResponse, next.PHP.MaxResponse}, // memory per request
	}
	for _, f := range fields {
		a, errA := yaml.Marshal(f.a)
		b, errB := yaml.Marshal(f.b)
		if errA != nil || errB != nil || string(a) != string(b) {
			return f.key
		}
	}
	return ""
}

// rawPutConflict returns the first hostname of next (its host or an alias)
// that a domain other than the one being edited already owns, as a host or an
// alias. A redirect domain that points at next's own host is the alias
// mechanism and does not count, as in Update.
func rawPutConflict(all []config.Domain, editing string, next config.Domain) string {
	editIdx := findDomainIndex(all, editing)
	others := make([]config.Domain, 0, len(all))
	for i, d := range all {
		if i == editIdx {
			continue
		}
		others = append(others, d)
	}
	host := domainutil.NormalizeDomainHostname(next.Host)
	for _, name := range append([]string{host}, next.Aliases...) {
		name = domainutil.NormalizeDomainHostname(name)
		if name == "" {
			continue
		}
		if domainutil.FindDomainHostnameConflictAllowingRedirect(others, -1, name, host) != "" {
			return name
		}
	}
	return ""
}

// fpmSocketBranchRE picks the PHP branch out of a socket file name such as
// php8.4-fpm.sock or php8.4.sock.
var fpmSocketBranchRE = regexp.MustCompile(`php(\d+\.\d+)(?:-fpm)?\.sock$`)

// versionForRequestedFPM returns the detected PHP version whose engine the
// address names: an exact listen/socket match first, then the branch in a
// socket file name. "" when the address names no detected engine.
func versionForRequestedFPM(addr string, status []phpmanager.PHPStatus) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	bare := strings.TrimPrefix(addr, "unix:")
	for _, st := range status {
		if st.Disabled {
			continue
		}
		if st.ListenAddr != "" && (st.ListenAddr == addr || strings.TrimPrefix(st.ListenAddr, "unix:") == bare) {
			return st.Version
		}
		if st.SocketPath != "" && st.SocketPath == bare {
			return st.Version
		}
	}
	m := fpmSocketBranchRE.FindStringSubmatch(bare)
	if m == nil || !strings.HasPrefix(bare, "/") {
		return ""
	}
	for _, st := range status {
		if !st.Disabled && strings.Contains(st.SAPI, "fpm") && (st.Version == m[1] || strings.HasPrefix(st.Version, m[1]+".")) {
			return st.Version
		}
	}
	for _, st := range status {
		if !st.Disabled && (st.Version == m[1] || strings.HasPrefix(st.Version, m[1]+".")) {
			return st.Version
		}
	}
	return ""
}
