// Package php provides admin API handlers for PHP-FPM lifecycle management.
// Extracted from the admin package following the same pattern as
// internal/admin/database (refactor.md A17).
package php

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/phpmanager"
	"github.com/uwaserver/uwas/internal/respond"
)

// Deps is the interface the sub-package needs from the admin Server.
type Deps interface {
	// Auth
	RequireAdmin(w http.ResponseWriter, r *http.Request) bool
	RequireDomainAccess(w http.ResponseWriter, r *http.Request, domain, action string) bool
	CanManageDomain(r *http.Request, domain string) bool
	// Logging
	LogInfo(msg string, args ...any)
	LogWarn(msg string, args ...any)
	LogError(msg string, args ...any)
	// Audit
	RecordAudit(r *http.Request, action, detail string, success bool)
	// Pagination
	ParsePagination(r *http.Request) (limit, offset int)
	// Task queue
	TaskActive() *TaskInfo
	TaskSubmit(category, name, action string, fn func(appendOutput func(string)) error) *TaskInfo
	TaskActiveByType(typ string) *TaskInfo
	TaskLatestByType(typ string) *TaskInfo
	// Config access
	DomainRoot(domain string) string
	SetDomainFPMAddress(domain, addr string)
	PersistConfig() error
	NotifyDomainChange()
	PersistDomainPHPOverrides(domain string)
	// PHP manager (read at call time so direct s.phpMgr assignments work)
	PHPManager() *phpmanager.Manager
	// PHP install (test seam)
	PhpRunInstall(version string) (string, error)
	// PHP update / uninstall (test seams)
	PhpRunUpdate(version string) (string, error)
	PhpRunUninstall(version string, purge bool) (string, error)
}

// TaskInfo is a minimal description of a background task.
type TaskInfo struct {
	ID     string
	Name   string
	Type   string
	Action string
	Status string
	Output string
	Error  string
}

// Handler holds PHP admin API handlers.
type Handler struct {
	deps Deps
	// poolMu runs one assignment, version or pool change at a time. A change
	// stores php.pool or php.version, sets the manager's state and moves the
	// worker; a second change running in between left the config on one pool
	// or version and the domain on the other (F72100, F72972).
	poolMu sync.Mutex
}

// New creates a PHP Handler.
func New(deps Deps) *Handler {
	return &Handler{deps: deps}
}

// ── Helpers ──

// setDomainVersion stores php.version for domain, so the next start assigns
// the same version (F72101). It returns the previous value; ok is false when
// the server cannot store it or does not know the domain.
func (h *Handler) setDomainVersion(domain, version string) (old string, ok bool) {
	if v, can := h.deps.(interface {
		SetDomainPHPVersion(domain, version string) (string, bool)
	}); can {
		return v.SetDomainPHPVersion(domain, version)
	}
	return "", false
}

// restoreAssignment puts a domain back on the PHP assignment it had before a
// failed change. The worker may have to move to another port (the stopped one
// can still hold the old address), so the config gets the address it really
// listens on: storing the old one left the site without PHP (F72971).
func (h *Handler) restoreAssignment(mgr *phpmanager.Manager, old *phpmanager.DomainPHP, root string, overrides map[string]string) {
	mgr.UnassignDomain(old.Domain)
	mgr.RegisterExistingDomain(old.Domain, old.Version, old.ListenAddr, root, overrides)
	addr := old.ListenAddr
	if old.Running {
		if err := mgr.StartDomain(old.Domain); err != nil && mgr.RunningAddrForDomain(old.Domain) == "" {
			h.deps.LogWarn("PHP could not be restarted after a failed change", "domain", old.Domain, "error", err)
		}
		if a := mgr.RunningAddrForDomain(old.Domain); a != "" {
			addr = a
		}
	}
	h.deps.SetDomainFPMAddress(old.Domain, addr)
}

func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	respond.Error(w, code, msg)
}

// validPHPVersion reports whether s is a bare PHP version of the form N.N.
func validPHPVersion(s string) bool {
	dot := false
	before, after := 0, 0
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			if dot {
				after++
			} else {
				before++
			}
		case c == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return dot && before > 0 && after > 0
}

// ── Handlers ──

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	statuses := h.deps.PHPManager().Status()
	limit, offset := h.deps.ParsePagination(r)
	items, total := paginateSlice(statuses, limit, offset)
	jsonResponse(w, map[string]any{
		"items": items, "total": total, "limit": limit, "offset": offset,
	})
}

func (h *Handler) InstallInfo(w http.ResponseWriter, r *http.Request) {
	version := r.URL.Query().Get("version")
	if version == "" {
		version = "8.3"
	}
	jsonResponse(w, phpmanager.GetInstallInfo(version))
}

func (h *Handler) Install(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Version == "" {
		req.Version = "8.3"
	}
	if !validPHPVersion(req.Version) {
		jsonError(w, "invalid PHP version (expected N.N, e.g. 8.3)", http.StatusBadRequest)
		return
	}
	if !phpmanager.SupportedBranch(req.Version) {
		jsonError(w, "PHP "+req.Version+" is end-of-life; only 8.2 and newer can be installed", http.StatusBadRequest)
		return
	}
	// Serialize the Active() check and Submit() with the other installers
	// (package installs, setup wizard, database install) when the deps offer it.
	if l, ok := h.deps.(interface{ InstallLock() (unlock func()) }); ok {
		defer l.InstallLock()()
	}
	if active := h.deps.TaskActive(); active != nil {
		jsonError(w, fmt.Sprintf("another installation in progress: %s (%s)", active.Name, active.ID), http.StatusConflict)
		return
	}
	info := phpmanager.GetInstallInfo(req.Version)
	h.deps.LogInfo("starting PHP install", "version", req.Version, "distro", info.Distro)
	h.deps.RecordAudit(r, "php.install", "version: "+req.Version, true)
	task := h.deps.TaskSubmit("php", req.Version, "install", func(appendOutput func(string)) error {
		output, err := h.deps.PhpRunInstall(req.Version)
		appendOutput(output)
		if err != nil {
			h.deps.LogError("PHP install failed", "version", req.Version, "error", err)
			return err
		}
		if mgr := h.deps.PHPManager(); mgr != nil {
			_ = mgr.Detect() // pick up the new binaries without a manual rescan
		}
		h.deps.LogInfo("PHP install complete", "version", req.Version)
		return nil
	})
	jsonResponse(w, map[string]string{
		"status":  "started",
		"task_id": task.ID,
		"version": req.Version,
		"distro":  info.Distro,
	})
}

func (h *Handler) InstallStatus(w http.ResponseWriter, r *http.Request) {
	// Output of the host-wide install task: same audience as /tasks.
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if t := h.deps.TaskActiveByType("php"); t != nil {
		jsonResponse(w, map[string]any{
			"status": t.Status, "output": t.Output, "error": t.Error,
			"task_id": t.ID, "version": t.Name, "action": t.Action,
		})
		return
	}
	if t := h.deps.TaskLatestByType("php"); t != nil {
		jsonResponse(w, map[string]any{
			"status": t.Status, "output": t.Output, "error": t.Error,
			"task_id": t.ID, "version": t.Name, "action": t.Action,
		})
		return
	}
	jsonResponse(w, map[string]string{"status": "idle"})
}

func (h *Handler) Config(w http.ResponseWriter, r *http.Request) {
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	version := r.PathValue("version")
	cfg, err := h.deps.PHPManager().GetConfig(version)
	if err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	jsonResponse(w, cfg)
}

func (h *Handler) ConfigUpdate(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	version := r.PathValue("version")
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Key == "" {
		jsonError(w, "key is required", http.StatusBadRequest)
		return
	}
	if err := h.deps.PHPManager().SetConfig(version, req.Key, req.Value); err != nil {
		h.deps.RecordAudit(r, "php.config_update", fmt.Sprintf("version: %s, key: %s: %s", version, req.Key, err.Error()), false)
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, phpmanager.ErrInvalidDirective):
			status = http.StatusBadRequest
		case errors.Is(err, phpmanager.ErrVersionNotFound):
			status = http.StatusNotFound
		}
		jsonError(w, err.Error(), status)
		return
	}
	h.deps.RecordAudit(r, "php.config_update", fmt.Sprintf("version: %s, key: %s", version, req.Key), true)
	restarted := h.applyPHPINI(version)
	jsonResponse(w, map[string]any{"status": "updated", "key": req.Key, "value": req.Value, "restarted": restarted})
}

func (h *Handler) Extensions(w http.ResponseWriter, r *http.Request) {
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	version := r.PathValue("version")
	exts, err := h.deps.PHPManager().GetExtensions(version)
	if err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	jsonResponse(w, exts)
}

func (h *Handler) Start(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	version := r.PathValue("version")
	var req struct {
		ListenAddr string `json:"listen_addr"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	if req.ListenAddr == "" {
		req.ListenAddr = "127.0.0.1:9000"
	}
	if err := h.deps.PHPManager().StartFPM(version, req.ListenAddr); err != nil {
		h.deps.RecordAudit(r, "php.start", fmt.Sprintf("version: %s: %s", version, err.Error()), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "php.start", fmt.Sprintf("version: %s, listen: %s", version, req.ListenAddr), true)
	jsonResponse(w, map[string]string{"status": "started", "version": version, "listen": req.ListenAddr})
}

func (h *Handler) Stop(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	version := r.PathValue("version")
	if err := h.deps.PHPManager().StopFPM(version); err != nil {
		h.deps.RecordAudit(r, "php.stop", fmt.Sprintf("version: %s: %s", version, err.Error()), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "php.stop", fmt.Sprintf("version: %s", version), true)
	jsonResponse(w, map[string]string{"status": "stopped", "version": version})
}

func (h *Handler) Restart(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	version := r.PathValue("version")
	if err := h.deps.PHPManager().RestartFPM(version); err != nil {
		h.deps.RecordAudit(r, "php.restart", fmt.Sprintf("version: %s: %s", version, err.Error()), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "php.restart", fmt.Sprintf("version: %s", version), true)
	jsonResponse(w, map[string]string{"status": "restarted", "version": version})
}

// applyPHPINI makes a saved php.ini take effect: UWAS-managed workers are
// restarted, and when the file belongs to the system php-fpm (#133) that
// service is reloaded. It reports whether either happened.
func (h *Handler) applyPHPINI(version string) bool {
	mgr := h.deps.PHPManager()
	restarted := mgr.RestartFPM(version) == nil
	if _, sapi := mgr.ConfigTarget(version); sapi == "fpm-fcgi" {
		if err := mgr.ReloadSystemFPM(version); err != nil {
			h.deps.LogWarn("system php-fpm reload failed", "version", version, "error", err)
		} else {
			restarted = true
		}
	}
	return restarted
}

func (h *Handler) ConfigRawGet(w http.ResponseWriter, r *http.Request) {
	// The server-wide php.ini is admin-only to edit, so it is admin-only to read (F431).
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	version := r.PathValue("version")
	content, err := h.deps.PHPManager().GetConfigRaw(version)
	if err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	path, sapi := h.deps.PHPManager().ConfigTarget(version)
	jsonResponse(w, map[string]string{"content": content, "version": version, "path": path, "sapi": sapi})
}

func (h *Handler) ConfigRawPut(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	version := r.PathValue("version")
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if err := h.deps.PHPManager().SetConfigRaw(version, req.Content); err != nil {
		h.deps.RecordAudit(r, "php.config_raw_put", fmt.Sprintf("version: %s", version), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.LogInfo("PHP config raw updated", "version", version)
	restarted := h.applyPHPINI(version)
	h.deps.RecordAudit(r, "php.config_raw_put", fmt.Sprintf("version: %s, bytes: %d, restarted: %t", version, len(req.Content), restarted), true)
	jsonResponse(w, map[string]any{"status": "saved", "version": version, "restarted": restarted})
}

func (h *Handler) Enable(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	version := r.PathValue("version")
	h.deps.PHPManager().EnableVersion(version)
	h.deps.LogInfo("PHP version enabled", "version", version)
	h.deps.RecordAudit(r, "php.enable", fmt.Sprintf("version: %s", version), true)
	jsonResponse(w, map[string]string{"status": "enabled", "version": version})
}

func (h *Handler) Disable(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	version := r.PathValue("version")
	if err := h.deps.PHPManager().DisableVersion(version); err != nil {
		h.deps.RecordAudit(r, "php.disable", fmt.Sprintf("version: %s", version), false)
		jsonError(w, err.Error(), http.StatusConflict)
		return
	}
	h.deps.LogInfo("PHP version disabled", "version", version)
	h.deps.RecordAudit(r, "php.disable", fmt.Sprintf("version: %s", version), true)
	jsonResponse(w, map[string]string{"status": "disabled", "version": version})
}

// ── Per-domain PHP ──

func (h *Handler) DomainsList(w http.ResponseWriter, r *http.Request) {
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	// Non-admin users only see the domains they may manage (F430).
	all := h.deps.PHPManager().GetDomainInstances()
	visible := make([]phpmanager.DomainPHP, 0, len(all))
	for _, dp := range all {
		if h.deps.CanManageDomain(r, dp.Domain) {
			visible = append(visible, dp)
		}
	}
	jsonResponse(w, visible)
}

func (h *Handler) DomainAssign(w http.ResponseWriter, r *http.Request) {
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Domain  string `json:"domain"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Domain == "" {
		jsonError(w, "domain is required", http.StatusBadRequest)
		return
	}
	if req.Version == "" {
		jsonError(w, "version is required", http.StatusBadRequest)
		return
	}
	if !h.deps.RequireDomainAccess(w, r, req.Domain, "php.assign") {
		return
	}
	h.poolMu.Lock()
	defer h.poolMu.Unlock()
	domRoot := h.deps.DomainRoot(req.Domain)
	dp, err := h.deps.PHPManager().AssignDomainWithRoot(req.Domain, req.Version, domRoot)
	if err != nil {
		jsonError(w, err.Error(), http.StatusConflict)
		return
	}
	// The domain's php.ini overrides (memory_limit, upload size, ...) stay in
	// its config across Remove -> Assign; carry them onto the new assignment
	// instead of starting it from the engine defaults (#152).
	if p, ok := h.deps.(interface {
		DomainPHPOverrides(domain string) map[string]string
	}); ok {
		for k, v := range p.DomainPHPOverrides(req.Domain) {
			if err := h.deps.PHPManager().SetDomainConfig(req.Domain, k, v); err != nil {
				h.deps.LogWarn("PHP override not carried over", "domain", req.Domain, "key", k, "error", err)
			}
		}
	}
	oldAddr := ""
	if a, ok := h.deps.(interface{ DomainFPMAddress(domain string) string }); ok {
		oldAddr = a.DomainFPMAddress(req.Domain)
	}
	prevVersion, versionSet := h.setDomainVersion(req.Domain, dp.Version)
	h.deps.SetDomainFPMAddress(req.Domain, dp.ListenAddr)
	if err := h.deps.PersistConfig(); err != nil {
		// Reported as failed, so nothing of it stays: a second try was refused
		// because the domain "already has a PHP assignment" (F73766).
		h.deps.PHPManager().UnassignDomain(req.Domain)
		if versionSet {
			h.setDomainVersion(req.Domain, prevVersion)
		}
		h.deps.SetDomainFPMAddress(req.Domain, oldAddr)
		h.deps.LogWarn("PHP assign persist failed", "domain", req.Domain, "error", err)
		h.deps.RecordAudit(r, "php.assign", req.Domain+": "+err.Error(), false)
		jsonError(w, "failed to persist config", http.StatusInternalServerError)
		return
	}
	h.deps.NotifyDomainChange()
	res := assignResult{DomainPHP: dp}
	if err := h.deps.PHPManager().StartDomain(req.Domain); err != nil {
		h.deps.LogWarn("PHP start after assign failed", "domain", req.Domain, "error", err)
		res.StartError = err.Error()
	}
	h.deps.RecordAudit(r, "php.assign", req.Domain+": PHP "+req.Version+" → "+dp.ListenAddr, true)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(res)
}

// assignResult is an assignment that is stored, with the reason its worker is
// not running, if so: the site serves no PHP until that is fixed (F73752).
type assignResult struct {
	*phpmanager.DomainPHP
	StartError string `json:"start_error,omitempty"`
}

// DomainChangeVersion is POST /api/v1/php/domains/{domain}/version {"version": "8.5"}:
// moves an assigned domain to another PHP version in one step, keeping its
// php.ini overrides. Before, the only way was Remove (the site stops serving
// PHP) and then Assign (#134). If the new version cannot be assigned, the old
// assignment is restored.
func (h *Handler) DomainChangeVersion(w http.ResponseWriter, r *http.Request) {
	mgr := h.deps.PHPManager()
	if mgr == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	domain := r.PathValue("domain")
	if !h.deps.RequireDomainAccess(w, r, domain, "php.assign") {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	var req struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Version == "" {
		jsonError(w, "version is required", http.StatusBadRequest)
		return
	}
	h.poolMu.Lock()
	defer h.poolMu.Unlock()
	var old *phpmanager.DomainPHP
	for _, dp := range mgr.GetDomainInstances() {
		if dp.Domain == domain {
			d := dp
			old = &d
			break
		}
	}
	if old == nil {
		jsonError(w, "domain has no PHP assignment; assign one first", http.StatusNotFound)
		return
	}
	overrides := make(map[string]string, len(old.ConfigOverrides))
	for k, v := range old.ConfigOverrides {
		overrides[k] = v
	}
	root := h.deps.DomainRoot(domain)
	reassign := func(version string) (*phpmanager.DomainPHP, error) {
		dp, err := mgr.AssignDomainWithRoot(domain, version, root)
		if err != nil {
			return nil, err
		}
		for k, v := range overrides {
			if err := mgr.SetDomainConfig(domain, k, v); err != nil {
				h.deps.LogWarn("PHP override not carried over", "domain", domain, "key", k, "error", err)
			}
		}
		return dp, nil
	}
	restoreOld := func() {
		h.restoreAssignment(mgr, old, root, overrides)
		if err := h.deps.PersistConfig(); err != nil {
			h.deps.LogWarn("PHP version rollback not persisted", "domain", domain, "error", err)
		}
		h.deps.NotifyDomainChange()
	}

	mgr.UnassignDomain(domain)
	dp, err := reassign(req.Version)
	if err != nil {
		restoreOld()
		h.deps.RecordAudit(r, "php.change_version", domain+": "+old.Version+" → "+req.Version+": "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusConflict)
		return
	}
	prevVersion, versionSet := h.setDomainVersion(domain, dp.Version)
	h.deps.SetDomainFPMAddress(domain, dp.ListenAddr)
	if err := h.deps.PersistConfig(); err != nil {
		if versionSet {
			h.setDomainVersion(domain, prevVersion)
		}
		restoreOld()
		h.deps.RecordAudit(r, "php.change_version", domain+": "+err.Error(), false)
		jsonError(w, "failed to persist config", http.StatusInternalServerError)
		return
	}
	h.deps.NotifyDomainChange()
	res := assignResult{DomainPHP: dp}
	if err := mgr.StartDomain(domain); err != nil {
		h.deps.LogWarn("PHP start after version change failed", "domain", domain, "error", err)
		res.StartError = err.Error()
	}
	h.deps.RecordAudit(r, "php.change_version", domain+": PHP "+old.Version+" → "+dp.Version+" ("+dp.ListenAddr+")", true)
	jsonResponse(w, res)
}

// DomainChangePool is POST /api/v1/php/domains/{domain}/pool
// {"pool": "dedicated"|"shared"}. A dedicated domain gets a PHP worker of its
// own (php-cgi, or a php-fpm master with one pool) instead of the detected
// system php-fpm socket. Its php.ini overrides only take effect there: the
// shared pool serves every domain, and php-fpm keeps a value one request sets
// for the requests after it, whatever domain they are for (#127). The
// assignment is moved in one step, keeping version and overrides; if the new
// worker cannot be started, the old assignment is restored.
func (h *Handler) DomainChangePool(w http.ResponseWriter, r *http.Request) {
	mgr := h.deps.PHPManager()
	if mgr == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	cfg, ok := h.deps.(interface {
		SetDomainPHPPool(domain, pool string) (string, bool)
	})
	if !ok {
		jsonError(w, "changing the PHP pool is not supported here", http.StatusNotImplemented)
		return
	}
	domain := r.PathValue("domain")
	if !h.deps.RequireDomainAccess(w, r, domain, "php.assign") {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	var req struct {
		Pool string `json:"pool"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.Pool != "shared" && req.Pool != config.PHPPoolDedicated) {
		jsonError(w, `pool must be "shared" or "dedicated"`, http.StatusBadRequest)
		return
	}
	h.poolMu.Lock()
	defer h.poolMu.Unlock()
	want := req.Pool == config.PHPPoolDedicated
	stored := ""
	if want {
		stored = config.PHPPoolDedicated
	}
	oldPool, found := cfg.SetDomainPHPPool(domain, stored)
	if !found {
		jsonError(w, "no PHP domain "+domain, http.StatusNotFound)
		return
	}
	wasDedicated := mgr.DomainPoolDedicated(domain)

	var old *phpmanager.DomainPHP
	for _, dp := range mgr.GetDomainInstances() {
		if dp.Domain == domain {
			d := dp
			old = &d
			break
		}
	}

	mgr.SetDomainPool(domain, want)
	if old == nil {
		// Not assigned: the choice applies when PHP is next assigned.
		if err := h.deps.PersistConfig(); err != nil {
			cfg.SetDomainPHPPool(domain, oldPool)
			mgr.SetDomainPool(domain, wasDedicated)
			h.deps.RecordAudit(r, "php.change_pool", domain+": "+err.Error(), false)
			jsonError(w, "failed to persist config", http.StatusInternalServerError)
			return
		}
		h.deps.RecordAudit(r, "php.change_pool", domain+": "+req.Pool+" (not assigned)", true)
		jsonResponse(w, map[string]string{"domain": domain, "pool": req.Pool, "status": "saved"})
		return
	}

	overrides := make(map[string]string, len(old.ConfigOverrides))
	for k, v := range old.ConfigOverrides {
		overrides[k] = v
	}
	root := h.deps.DomainRoot(domain)
	assign := func() (*phpmanager.DomainPHP, error) {
		dp, err := mgr.AssignDomainWithRoot(domain, old.Version, root)
		if err != nil {
			return nil, err
		}
		for k, v := range overrides {
			if err := mgr.SetDomainConfig(domain, k, v); err != nil {
				h.deps.LogWarn("PHP override not carried over", "domain", domain, "key", k, "error", err)
			}
		}
		return dp, nil
	}
	// The address of a worker of the domain's own names no version: store
	// it, or the next start moves the domain to the default one (F72101).
	prevVersion, versionSet := h.setDomainVersion(domain, old.Version)
	restoreOld := func() {
		if versionSet {
			h.setDomainVersion(domain, prevVersion)
		}
		cfg.SetDomainPHPPool(domain, oldPool)
		mgr.SetDomainPool(domain, wasDedicated)
		h.restoreAssignment(mgr, old, root, overrides)
	}
	fail := func(status int, msg string) {
		restoreOld()
		if err := h.deps.PersistConfig(); err != nil {
			h.deps.LogWarn("PHP pool rollback not persisted", "domain", domain, "error", err)
		}
		h.deps.NotifyDomainChange()
		h.deps.RecordAudit(r, "php.change_pool", domain+": "+req.Pool+": "+msg, false)
		jsonError(w, msg, status)
	}

	mgr.UnassignDomain(domain)
	dp, err := assign()
	if err != nil {
		fail(http.StatusConflict, err.Error())
		return
	}
	// Start before the config points at the new address, so a worker that
	// cannot run (no php-cgi or php-fpm binary for the version) leaves the
	// site on its old pool rather than on nothing.
	if err := mgr.StartDomain(domain); err != nil {
		fail(http.StatusConflict, "PHP worker could not be started: "+err.Error())
		return
	}
	addr := dp.ListenAddr
	if a := mgr.RunningAddrForDomain(domain); a != "" {
		addr = a
	}
	h.deps.SetDomainFPMAddress(domain, addr)
	if err := h.deps.PersistConfig(); err != nil {
		fail(http.StatusInternalServerError, "failed to persist config")
		return
	}
	h.deps.NotifyDomainChange()
	h.deps.RecordAudit(r, "php.change_pool", domain+": "+req.Pool+" ("+addr+")", true)
	for _, cur := range mgr.GetDomainInstances() {
		if cur.Domain == domain {
			jsonResponse(w, cur)
			return
		}
	}
	jsonResponse(w, dp)
}

func (h *Handler) DomainUnassign(w http.ResponseWriter, r *http.Request) {
	mgr := h.deps.PHPManager()
	if mgr == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	domain := r.PathValue("domain")
	if !h.deps.RequireDomainAccess(w, r, domain, "php.unassign") {
		return
	}
	h.poolMu.Lock()
	defer h.poolMu.Unlock()
	oldAddress := ""
	for _, dp := range mgr.GetDomainInstances() {
		if dp.Domain == domain {
			oldAddress = dp.ListenAddr
			break
		}
	}
	// Remove the persisted routing first. If persistence fails, restore the
	// in-memory config and leave the live PHP assignment untouched so the
	// request cannot report failure while a restart resurrects the old route.
	h.deps.SetDomainFPMAddress(domain, "")
	if err := h.deps.PersistConfig(); err != nil {
		h.deps.SetDomainFPMAddress(domain, oldAddress)
		h.deps.RecordAudit(r, "php.unassign", "domain: "+domain+": "+err.Error(), false)
		jsonError(w, "failed to persist config", http.StatusInternalServerError)
		return
	}
	h.deps.NotifyDomainChange()
	mgr.UnassignDomain(domain)
	h.deps.RecordAudit(r, "php.unassign", "domain: "+domain, true)
	jsonResponse(w, map[string]string{"status": "unassigned", "domain": domain})
}

func (h *Handler) DomainStart(w http.ResponseWriter, r *http.Request) {
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	domain := r.PathValue("domain")
	if !h.deps.CanManageDomain(r, domain) {
		h.deps.RecordAudit(r, "php.domain_start", "domain: "+domain+" (forbidden)", false)
		jsonError(w, "forbidden: cannot manage this domain", http.StatusForbidden)
		return
	}
	if err := h.deps.PHPManager().StartDomain(domain); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "started", "domain": domain})
}

func (h *Handler) DomainStop(w http.ResponseWriter, r *http.Request) {
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	domain := r.PathValue("domain")
	if !h.deps.CanManageDomain(r, domain) {
		h.deps.RecordAudit(r, "php.domain_stop", "domain: "+domain+" (forbidden)", false)
		jsonError(w, "forbidden: cannot manage this domain", http.StatusForbidden)
		return
	}
	if err := h.deps.PHPManager().StopDomain(domain); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "stopped", "domain": domain})
}

func (h *Handler) DomainConfigGet(w http.ResponseWriter, r *http.Request) {
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	domain := r.PathValue("domain")
	if !h.deps.CanManageDomain(r, domain) {
		h.deps.RecordAudit(r, "php.domain_config_get", "domain: "+domain+" (forbidden)", false)
		jsonError(w, "forbidden: cannot manage this domain", http.StatusForbidden)
		return
	}
	cfg := h.deps.PHPManager().GetDomainConfig(domain)
	if cfg == nil {
		jsonError(w, "domain not found or no PHP assignment", http.StatusNotFound)
		return
	}
	jsonResponse(w, cfg)
}

func (h *Handler) DomainConfigPut(w http.ResponseWriter, r *http.Request) {
	if h.deps.PHPManager() == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	domain := r.PathValue("domain")
	if !h.deps.CanManageDomain(r, domain) {
		h.deps.RecordAudit(r, "php.domain_config_put", "domain: "+domain+" (forbidden)", false)
		jsonError(w, "forbidden: cannot manage this domain", http.StatusForbidden)
		return
	}
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Key == "" {
		jsonError(w, "key is required", http.StatusBadRequest)
		return
	}
	if err := h.deps.PHPManager().SetDomainConfig(domain, req.Key, req.Value); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, phpmanager.ErrDomainNotAssigned) {
			status = http.StatusNotFound
		}
		jsonError(w, err.Error(), status)
		return
	}
	if p, ok := h.deps.(interface{ PersistDomainPHPOverridesErr(string) error }); ok {
		if err := p.PersistDomainPHPOverridesErr(domain); err != nil {
			h.deps.RecordAudit(r, "php.domain_config_put", "domain: "+domain+": "+err.Error(), false)
			jsonError(w, "override applied but could not be persisted: "+err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		h.deps.PersistDomainPHPOverrides(domain)
	}
	restarted := false
	if err := h.deps.PHPManager().RestartDomain(domain); err == nil {
		restarted = true
	}
	jsonResponse(w, map[string]any{"status": "updated", "domain": domain, "key": req.Key, "value": req.Value, "restarted": restarted})
}

// paginateSlice returns a paginated slice and the total count.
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

// AuthRoleAdmin is re-exported so the sub-package doesn't need to import auth
// directly for the role comparison. But we do import auth for UserFromContext
// which is needed by CanManageDomain in the Deps adapter.
var _ = auth.RoleAdmin // keep import alive for CanManageDomain adapter
