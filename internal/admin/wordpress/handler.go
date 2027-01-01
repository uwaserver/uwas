// Package wordpress provides admin API handlers for WordPress site
// management: install, detect, update core/plugins, fix permissions,
// security hardening, database optimization, and user management.
package wordpress

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/uwaserver/uwas/internal/pathsafe"
	wp "github.com/uwaserver/uwas/internal/wordpress"
)

// Deps is the interface the sub-package needs from the admin Server.
type Deps interface {
	// Auth
	RequireDomainAccess(w http.ResponseWriter, r *http.Request, domain, action string) bool
	CanAccessDomain(r *http.Request, domain string) bool
	// Domain root resolution (returns root path + ok)
	AuthorizedDomainRoot(w http.ResponseWriter, r *http.Request, domain, action string) (string, bool)
	// Config access
	DomainRoot(domain string) string
	GlobalWebRoot() string
	Domains() []wp.DomainInfo
	// Logging
	LogInfo(msg string, args ...any)
	// Audit
	RecordAudit(r *http.Request, action, detail string, success bool)
}

// installFn runs the install. It exists so a test can hold an install
// in flight: the duplicate-install response depends on h.result still saying
// "running", and racing a real wp.Install to observe that is only reliable
// when the install is slow.
var installFn = wp.Install

// Handler holds WordPress admin API handlers.
type Handler struct {
	deps   Deps
	mu     sync.Mutex
	result *wp.InstallResult
}

// New creates a WordPress Handler.
func New(deps Deps) *Handler { return &Handler{deps: deps} }

// Package-level install state (shared across requests).
var (
	// InstallMu is exported for admin adapter test compat.
	InstallMu sync.Mutex
	// InstallResult is exported for admin adapter test compat.
	InstallResult *wp.InstallResult
)

func jsonResponse(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// audit records an action that changed (or failed to change) a site. Updates,
// plugin actions, reinstall and permission fixes left no entry (F73259).
func (h *Handler) audit(r *http.Request, action, detail string, err error) {
	if err != nil {
		detail += ": " + err.Error()
	}
	h.deps.RecordAudit(r, action, detail, err == nil)
}

// plainHTTP reports whether SSL is off for the domain: an https link to it
// does not open.
func (h *Handler) plainHTTP(domain string) bool {
	for _, d := range h.deps.Domains() {
		if strings.EqualFold(d.Host, domain) {
			return d.PlainHTTP
		}
	}
	return false
}

// ── Handlers ──

func (h *Handler) Install(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req wp.InstallRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Domain == "" {
		jsonError(w, "domain is required", http.StatusBadRequest)
		return
	}
	if !h.deps.RequireDomainAccess(w, r, req.Domain, "wordpress.install") {
		return
	}

	// The install target and database come from the domain, never from the
	// body: the access check above covers req.Domain only, so a caller-chosen
	// web_root or db_name would let a domain user extract files into another
	// tenant's folder and GRANT itself another tenant's database.
	if req.DBName != "" || req.DBUser != "" {
		jsonError(w, "db_name and db_user are derived from the domain and cannot be set", http.StatusBadRequest)
		return
	}
	root := h.deps.DomainRoot(req.Domain)
	if root == "" {
		if webRoot := h.deps.GlobalWebRoot(); webRoot != "" {
			candidate := filepath.Join(webRoot, req.Domain, "public_html")
			if !pathsafe.IsWithinBase(webRoot, candidate) {
				jsonError(w, "invalid domain", http.StatusBadRequest)
				return
			}
			root = candidate
		}
	}
	if root == "" {
		jsonError(w, "domain document root is not configured", http.StatusInternalServerError)
		return
	}
	if req.WebRoot != "" && filepath.Clean(req.WebRoot) != filepath.Clean(root) {
		jsonError(w, "web_root must be the domain's document root", http.StatusBadRequest)
		return
	}
	req.WebRoot = root
	req.PlainHTTP = h.plainHTTP(req.Domain)

	if req.WebRoot != "" && wp.IsWordPress(req.WebRoot) {
		jsonError(w, "WordPress is already installed at "+req.WebRoot+". Use the Sites tab to manage it.", http.StatusConflict)
		return
	}

	h.mu.Lock()
	if h.result != nil && h.result.Status == "running" {
		h.mu.Unlock()
		jsonError(w, "WordPress install already in progress", http.StatusConflict)
		return
	}
	h.result = &wp.InstallResult{Status: "running", Domain: req.Domain}
	h.mu.Unlock()

	h.deps.LogInfo("starting WordPress install", "domain", req.Domain)
	h.deps.RecordAudit(r, "wordpress.install", "domain: "+req.Domain, true)

	go func() {
		result := h.runInstall(req)
		h.mu.Lock()
		h.result = &result
		h.mu.Unlock()
	}()

	jsonResponse(w, map[string]string{"status": "started", "domain": req.Domain})
}

// runInstall runs the install on its own goroutine, where nothing above it can
// recover a panic: one would end the whole server for every tenant. It becomes
// an error result the caller can read through InstallStatus instead (F51300).
func (h *Handler) runInstall(req wp.InstallRequest) (result wp.InstallResult) {
	defer func() {
		if rec := recover(); rec != nil {
			h.deps.LogInfo("WordPress install panicked", "domain", req.Domain, "panic", fmt.Sprint(rec))
			result = wp.InstallResult{Status: "error", Domain: req.Domain, WebRoot: req.WebRoot, Error: "install failed unexpectedly"}
		}
	}()
	return installFn(req)
}

func (h *Handler) InstallStatus(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	result := h.result
	h.mu.Unlock()
	// The result carries the new site's database password; only a caller
	// who may manage that domain sees it.
	if result == nil || !h.deps.CanAccessDomain(r, result.Domain) {
		jsonResponse(w, map[string]string{"status": "idle"})
		return
	}
	jsonResponse(w, result)
}

func (h *Handler) Sites(w http.ResponseWriter, r *http.Request) {
	var domains []wp.DomainInfo
	for _, d := range h.deps.Domains() {
		if h.deps.CanAccessDomain(r, d.Host) {
			domains = append(domains, d)
		}
	}
	sites := wp.DetectSites(domains)
	if sites == nil {
		sites = []wp.SiteInfo{}
	}
	jsonResponse(w, map[string]any{
		"items":  sites,
		"total":  len(sites),
		"limit":  50,
		"offset": 0,
	})
}

func (h *Handler) SiteDetail(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.detail")
	if !ok {
		return
	}
	if !wp.IsWordPress(root) {
		jsonError(w, "not a WordPress site", http.StatusBadRequest)
		return
	}
	sites := wp.DetectSites([]wp.DomainInfo{{Host: domain, WebRoot: root, PlainHTTP: h.plainHTTP(domain)}})
	if len(sites) == 0 {
		jsonError(w, "WordPress not detected", http.StatusNotFound)
		return
	}
	wp.EnrichSite(&sites[0])
	jsonResponse(w, sites[0])
}

func (h *Handler) UpdateCore(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.update_core")
	if !ok {
		return
	}
	if !wp.IsWordPress(root) {
		jsonError(w, "not a WordPress site", http.StatusBadRequest)
		return
	}
	out, err := wp.UpdateCore(root)
	h.audit(r, "wordpress.update_core", domain, err)
	if err != nil {
		jsonError(w, "update failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "updated", "output": out})
}

func (h *Handler) UpdatePlugins(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.update_plugins")
	if !ok {
		return
	}
	out, err := wp.UpdateAllPlugins(root)
	h.audit(r, "wordpress.update_plugins", domain, err)
	if err != nil {
		jsonError(w, "update failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "updated", "output": out})
}

func (h *Handler) PluginAction(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	action := r.PathValue("action")
	plugin := r.PathValue("plugin")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.plugin")
	if !ok {
		return
	}
	var out string
	var err error
	switch action {
	case "activate":
		out, err = wp.ActivatePlugin(root, plugin)
	case "deactivate":
		out, err = wp.DeactivatePlugin(root, plugin)
	case "delete":
		out, err = wp.DeletePlugin(root, plugin)
	case "update":
		out, err = wp.UpdatePlugin(root, plugin)
	default:
		jsonError(w, "invalid action: "+action, http.StatusBadRequest)
		return
	}
	h.audit(r, "wordpress.plugin", domain+": "+action+" "+plugin, err)
	if err != nil {
		jsonError(w, action+" failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": action + "d", "output": out})
}

func (h *Handler) FixPermissions(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.fix_permissions")
	if !ok {
		return
	}
	out, err := wp.FixPermissions(root)
	h.audit(r, "wordpress.fix_permissions", domain, err)
	if err != nil {
		jsonError(w, "fix failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "fixed", "output": out})
}

func (h *Handler) Reinstall(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.reinstall")
	if !ok {
		return
	}
	if !wp.IsWordPress(root) {
		jsonError(w, "not a WordPress site", http.StatusBadRequest)
		return
	}
	out, err := wp.ReinstallWordPress(root)
	h.audit(r, "wordpress.reinstall", domain, err)
	if err != nil {
		jsonError(w, "reinstall failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "reinstalled", "output": out})
}

func (h *Handler) ToggleDebug(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.debug")
	if !ok {
		return
	}
	if !wp.IsWordPress(root) {
		jsonError(w, "not a WordPress site", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Enable bool `json:"enable"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := wp.SetDebugMode(root, req.Enable); err != nil {
		jsonError(w, "toggle debug: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "wordpress.debug", fmt.Sprintf("domain: %s, enable: %v", domain, req.Enable), true)
	jsonResponse(w, map[string]any{"status": "ok", "debug": req.Enable})
}

func (h *Handler) ErrorLog(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.error_log")
	if !ok {
		return
	}
	content, size, err := readDebugLogTail(root, 100*1024)
	if err != nil {
		if os.IsNotExist(err) {
			jsonResponse(w, map[string]any{"log": "", "message": "No debug.log file — enable WP_DEBUG first, then reproduce the error"})
			return
		}
		jsonError(w, "read error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{"log": content, "size": size})
}

// readDebugLogTail returns the last max bytes of <root>/wp-content/debug.log
// and the file's size. The docroot is tenant-writable and the server reads as
// root, so wp-content and debug.log must not be symlinks (a planted
// debug.log -> /etc/shadow would otherwise be served), the file must be
// regular, and only the tail is read rather than the whole log.
func readDebugLogTail(root string, max int64) (string, int64, error) {
	dir := filepath.Join(root, "wp-content")
	logPath := filepath.Join(dir, "debug.log")
	for _, p := range []string{dir, logPath} {
		fi, err := os.Lstat(p)
		if err != nil {
			return "", 0, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", 0, fmt.Errorf("refusing to read through symlink %s", filepath.Base(p))
		}
	}
	lfi, err := os.Lstat(logPath)
	if err != nil {
		return "", 0, err
	}
	if !lfi.Mode().IsRegular() {
		return "", 0, fmt.Errorf("debug.log is not a regular file")
	}
	f, err := os.Open(logPath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	// The file opened must be the one checked above, not a swapped-in link.
	if !os.SameFile(lfi, fi) {
		return "", 0, fmt.Errorf("debug.log changed while opening")
	}
	size := fi.Size()
	if size > max {
		if _, err := f.Seek(size-max, io.SeekStart); err != nil {
			return "", 0, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return "", 0, err
	}
	return string(data), size, nil
}

func (h *Handler) Users(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.users")
	if !ok {
		return
	}
	users, err := wp.ListUsers(root)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, users)
}

func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.change_password")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Username == "" || req.Password == "" {
		jsonError(w, "username and password required", http.StatusBadRequest)
		return
	}
	if len(req.Password) < 8 {
		jsonError(w, "password must be at least 8 characters", http.StatusBadRequest)
		return
	}
	if err := wp.ChangeUserPassword(root, req.Username, req.Password); err != nil {
		jsonError(w, "password change failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "wordpress.change_password", domain+":"+req.Username, true)
	jsonResponse(w, map[string]string{"status": "ok"})
}

func (h *Handler) SecurityStatus(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.security")
	if !ok {
		return
	}
	status := wp.GetSecurityStatus(root)
	jsonResponse(w, status)
}

func (h *Handler) Harden(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.harden")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var opts wp.HardenOptions
	if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	output, err := wp.Harden(root, opts)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "wordpress.harden", domain, true)
	jsonResponse(w, map[string]string{"status": "ok", "output": output})
}

func (h *Handler) OptimizeDB(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.deps.AuthorizedDomainRoot(w, r, domain, "wordpress.optimize_db")
	if !ok {
		return
	}
	result, err := wp.OptimizeDatabase(root)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "wordpress.optimize_db", domain, true)
	jsonResponse(w, result)
}
