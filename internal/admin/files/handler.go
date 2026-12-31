// Package files provides admin API handlers for the file manager
// (list, read, write, delete, mkdir, upload, disk usage) and cron job
// management (list, add, delete).
package files

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/cronjob"
	"github.com/uwaserver/uwas/internal/domainroot"
	"github.com/uwaserver/uwas/internal/filemanager"
	"github.com/uwaserver/uwas/internal/pathsafe"
	"github.com/uwaserver/uwas/internal/respond"
)

// Deps is the interface the sub-package needs from the admin Server.
type Deps interface {
	RequireAdmin(w http.ResponseWriter, r *http.Request) bool
	RequirePin(w http.ResponseWriter, r *http.Request) bool
	RequireDomainAccess(w http.ResponseWriter, r *http.Request, domain, action string) bool
	CanAccessDomain(r *http.Request, domain string) bool
	CronMonitor() *cronjob.Monitor
	RecordAudit(r *http.Request, action, detail string, success bool)
	ParsePagination(r *http.Request) (limit, offset int)
	LogInfo(msg string, args ...any)
	// Config access
	Domains() []config.Domain
	WebRoot() string
	// Apps manager (may be nil)
	AppsManager() *apps.Manager
	// Auth manager presence (nil = single-user, everyone is admin)
	AuthEnabled() bool
}

// Handler holds file manager and cron admin API handlers.
type Handler struct {
	deps Deps
}

// New creates a files Handler.
func New(deps Deps) *Handler {
	return &Handler{deps: deps}
}

func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// PaginatedResponse wraps a list response with pagination metadata.
type PaginatedResponse[T any] struct {
	Items  []T `json:"items"`
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

// prepareFileEntries filters by name (optional q) and sorts directories first,
// then name, so each page is a stable slice of the full directory.
func prepareFileEntries(entries []filemanager.Entry, query string) []filemanager.Entry {
	if entries == nil {
		entries = []filemanager.Entry{}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q != "" {
		filtered := make([]filemanager.Entry, 0, len(entries))
		for _, e := range entries {
			if strings.Contains(strings.ToLower(e.Name), q) {
				filtered = append(filtered, e)
			}
		}
		entries = filtered
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries
}

func paginate[T any](items []T, limit, offset int) ([]T, int) {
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

// ── Types ──

// FileWorkspace describes a browsable filesystem root in the file manager.
type FileWorkspace struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Kind    string   `json:"kind"`
	Root    string   `json:"root,omitempty"`
	Host    string   `json:"host,omitempty"`
	AppName string   `json:"app_name,omitempty"`
	Runtime string   `json:"runtime,omitempty"`
	Domains []string `json:"domains,omitempty"`
}

// ── Domain root resolution ──

func appFileTargetName(target string) (string, bool) {
	target = strings.TrimSpace(target)
	for _, prefix := range []string{"app:", "apps://"} {
		if strings.HasPrefix(strings.ToLower(target), prefix) {
			name := strings.TrimSpace(target[len(prefix):])
			if idx := strings.IndexAny(name, "/?#"); idx >= 0 {
				name = name[:idx]
			}
			return name, name != ""
		}
	}
	return "", false
}

func (h *Handler) domainRootForFiles(domain string) (string, error) {
	if appName, ok := appFileTargetName(domain); ok {
		return h.appRootForFiles(appName)
	}

	domains := h.deps.Domains()
	var found *config.Domain
	for _, d := range domains {
		if sameConfiguredHost(d.Host, domain) {
			dd := d
			found = &dd
			break
		}
	}
	webRoot := h.deps.WebRoot()

	if found != nil {
		var store *apps.Store
		var instances []apps.Instance
		if mgr := h.deps.AppsManager(); mgr != nil {
			store = mgr.Store()
			instances = mgr.Instances()
		}
		return domainroot.ForDomainWithApps(*found, store, instances)
	}
	return domainroot.Fallback(webRoot, domain), nil
}

func (h *Handler) appRootForFiles(name string) (string, error) {
	mgr := h.deps.AppsManager()
	if mgr == nil {
		return "", fmt.Errorf("app %q root unavailable: apps manager is not initialized", name)
	}
	app, err := mgr.Store().Get(name)
	if err != nil {
		return "", fmt.Errorf("app %q root unavailable: %w", name, err)
	}
	if app == nil {
		return "", fmt.Errorf("app %q root unavailable: app not found", name)
	}
	if strings.TrimSpace(app.WorkDir) == "" {
		return "", fmt.Errorf("app %q root unavailable: work_dir is empty", name)
	}
	return app.WorkDir, nil
}

func (h *Handler) authorizedDomainRoot(w http.ResponseWriter, r *http.Request, domain, action string) (string, bool) {
	_, isApp := appFileTargetName(domain)
	if isApp {
		if h.deps.AuthEnabled() && !h.deps.RequireAdmin(w, r) {
			if action != "" {
				h.deps.RecordAudit(r, action, "app: "+domain+" (forbidden)", false)
			}
			return "", false
		}
	} else if !h.deps.RequireDomainAccess(w, r, domain, action) {
		return "", false
	}
	root, err := h.domainRootForFiles(domain)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return "", false
	}
	if root == "" {
		jsonError(w, "domain not found", http.StatusNotFound)
		return "", false
	}
	// Unknown (Fallback) workspaces must stay under web_root. Configured domain
	// roots and apps:// WorkDirs are validated at create time / intentionally
	// outside web_root.
	if !isApp {
		known := false
		for _, d := range h.deps.Domains() {
			if sameConfiguredHost(d.Host, domain) {
				known = true
				break
			}
		}
		if !known {
			webRoot := h.deps.WebRoot()
			if webRoot != "" && (!pathsafe.IsWithinBase(webRoot, root) || !pathsafe.IsWithinBaseResolved(webRoot, root)) {
				if action != "" {
					h.deps.RecordAudit(r, action, "domain: "+domain+" (root outside web root)", false)
				}
				jsonError(w, "invalid domain root", http.StatusBadRequest)
				return "", false
			}
		}
	}
	return root, true
}

// ── Handlers ──

func (h *Handler) Workspaces(w http.ResponseWriter, r *http.Request) {
	domains := h.deps.Domains()

	var instances []apps.Instance
	var storedApps []*apps.App
	if mgr := h.deps.AppsManager(); mgr != nil {
		instances = mgr.Instances()
		if loaded, _, err := mgr.Store().Load(); err == nil {
			storedApps = loaded
		}
	}

	appLinks := make(map[string][]string)
	items := make([]FileWorkspace, 0, len(domains)+len(storedApps)+len(instances))
	for _, d := range domains {
		if !h.deps.CanAccessDomain(r, d.Host) {
			continue
		}
		if appName, ok := domainroot.AppName(d); ok {
			appLinks[appName] = append(appLinks[appName], d.Host)
			continue
		}
		if appName, ok := domainroot.LocalAppName(d, instances); ok {
			appLinks[appName] = append(appLinks[appName], d.Host)
			continue
		}
		if config.DomainType(d.Type) == config.DomainTypeRedirect {
			continue
		}
		// Without a root of its own (a proxy to another program) a domain has no
		// files here: opening it answers "domain not found".
		root := strings.TrimSpace(d.Root)
		if root == "" {
			continue
		}
		items = append(items, FileWorkspace{
			ID: d.Host, Label: d.Host, Kind: "domain", Root: root, Host: d.Host,
		})
	}

	canSeeApps := !h.deps.AuthEnabled()
	if !canSeeApps {
		if user, ok := auth.UserFromContext(r.Context()); ok && user.Role == auth.RoleAdmin {
			canSeeApps = true
		}
	}
	if canSeeApps {
		appWorkspaces := make(map[string]FileWorkspace, len(storedApps)+len(instances))
		for _, app := range storedApps {
			if app == nil || strings.TrimSpace(app.WorkDir) == "" {
				continue
			}
			appWorkspaces[app.Name] = FileWorkspace{
				ID: "app:" + app.Name, Label: app.Name, Kind: "application",
				Root: app.WorkDir, AppName: app.Name, Runtime: string(app.Runtime),
			}
		}
		for _, inst := range instances {
			if strings.TrimSpace(inst.WorkDir) == "" {
				continue
			}
			appWorkspaces[inst.Name] = FileWorkspace{
				ID: "app:" + inst.Name, Label: inst.Name, Kind: "application",
				Root: inst.WorkDir, AppName: inst.Name, Runtime: string(inst.Runtime),
			}
		}
		for name, item := range appWorkspaces {
			ds := append([]string(nil), appLinks[name]...)
			sort.Strings(ds)
			item.Domains = ds
			items = append(items, item)
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Kind != items[j].Kind {
			return items[i].Kind == "domain"
		}
		return strings.ToLower(items[i].Label) < strings.ToLower(items[j].Label)
	})
	limit, offset := h.deps.ParsePagination(r)
	paged, total := paginate(items, limit, offset)
	jsonResponse(w, PaginatedResponse[FileWorkspace]{
		Items: paged, Total: total, Limit: limit, Offset: offset,
	})
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.authorizedDomainRoot(w, r, domain, "file.list")
	if !ok {
		return
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		jsonError(w, "failed to create directory: "+err.Error(), http.StatusInternalServerError)
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		path = "."
	}
	entries, err := filemanager.List(root, path)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	entries = prepareFileEntries(entries, r.URL.Query().Get("q"))
	limit, offset := h.deps.ParsePagination(r)
	items, total := paginate(entries, limit, offset)
	jsonResponse(w, PaginatedResponse[filemanager.Entry]{
		Items: items, Total: total, Limit: limit, Offset: offset,
	})
}

func (h *Handler) Read(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.authorizedDomainRoot(w, r, domain, "file.read")
	if !ok {
		return
	}
	path := r.URL.Query().Get("path")
	data, err := filemanager.ReadFile(root, path)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	lowerPath := strings.ToLower(path)
	if strings.HasSuffix(lowerPath, ".png") ||
		strings.HasSuffix(lowerPath, ".jpg") ||
		strings.HasSuffix(lowerPath, ".jpeg") ||
		strings.HasSuffix(lowerPath, ".gif") ||
		strings.HasSuffix(lowerPath, ".webp") ||
		strings.HasSuffix(lowerPath, ".svg") ||
		strings.HasSuffix(lowerPath, ".ico") {

		contentType := "application/octet-stream"
		switch {
		case strings.HasSuffix(lowerPath, ".png"):
			contentType = "image/png"
		case strings.HasSuffix(lowerPath, ".jpg") || strings.HasSuffix(lowerPath, ".jpeg"):
			contentType = "image/jpeg"
		case strings.HasSuffix(lowerPath, ".gif"):
			contentType = "image/gif"
		case strings.HasSuffix(lowerPath, ".webp"):
			contentType = "image/webp"
		case strings.HasSuffix(lowerPath, ".svg"):
			contentType = "image/svg+xml"
		case strings.HasSuffix(lowerPath, ".ico"):
			contentType = "image/x-icon"
		}

		w.Header().Set("Content-Type", contentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasSuffix(lowerPath, ".svg") {
			w.Header().Set("Content-Disposition", "attachment")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		}
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		w.Write(data)
		return
	}

	resp := map[string]string{"content": string(data), "path": path}
	if !utf8.Valid(data) {
		resp["read_only"] = "This file is not UTF-8 text (an older encoding such as Windows-1254, or a binary file). Saving it here would damage it; edit it over SFTP, or convert it to UTF-8 first."
	}
	jsonResponse(w, resp)
}

// existedBefore reports whether rel names something under root right now. It
// is only used to decide whether a write replaces data, so a path that does
// not resolve (or escapes root, which the write itself then rejects) counts as
// "did not exist": nothing is audited for a request that changes nothing.
func existedBefore(root, rel string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

// Write, Delete and Upload feed the audit log only for the changes that cannot
// be taken back: removing something and replacing an existing file. Creating
// a file or directory and saving from the editor are routine and would push
// the operations that matter out of the bounded audit ring.
func (h *Handler) Write(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.authorizedDomainRoot(w, r, domain, "file.write")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) { // it was called invalid JSON (F73258)
			jsonError(w, "file is too large to save here (10 MB at most); upload it or use SFTP instead", http.StatusRequestEntityTooLarge)
			return
		}
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Text with a replacement character for a file that is not UTF-8 is what
	// Read made of it: the bytes JSON could not carry are lost (F73801).
	if strings.ContainsRune(req.Content, utf8.RuneError) {
		if old, err := filemanager.ReadFile(root, req.Path); err == nil && !utf8.Valid(old) {
			jsonError(w, "not saved: the file is not UTF-8 text and characters would be lost; edit it over SFTP, or convert it to UTF-8 first", http.StatusConflict)
			return
		}
	}
	replaces := existedBefore(root, req.Path)
	if err := filemanager.WriteFile(root, req.Path, []byte(req.Content)); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if replaces {
		h.deps.RecordAudit(r, "file.overwrite", domain+": "+req.Path, true)
	}
	jsonResponse(w, map[string]string{"status": "written", "path": req.Path})
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequirePin(w, r) {
		return
	}
	domain := r.PathValue("domain")
	root, ok := h.authorizedDomainRoot(w, r, domain, "file.delete")
	if !ok {
		return
	}
	path := r.URL.Query().Get("path")
	if err := filemanager.Delete(root, path); err != nil {
		h.deps.RecordAudit(r, "file.delete", domain+": "+path+": "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.deps.RecordAudit(r, "file.delete", domain+": "+path, true)
	jsonResponse(w, map[string]string{"status": "deleted", "path": path})
}

func (h *Handler) Mkdir(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.authorizedDomainRoot(w, r, domain, "file.mkdir")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := filemanager.CreateDir(root, req.Path); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonResponse(w, map[string]string{"status": "created", "path": req.Path})
}

// uploadMemoryBytes is the multipart in-memory budget per upload request.
const uploadMemoryBytes = 8 << 20

// maxUploadFileSize is the largest file one upload may carry.
const maxUploadFileSize = 50 << 20

func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.authorizedDomainRoot(w, r, domain, "file.upload")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
	respond.AllowSlowUpload(w, r)
	// Only this much of the form is kept in memory; larger file parts are
	// spooled to temp files, so concurrent uploads do not each pin up to the
	// whole body in RAM (F7700).
	if err := r.ParseMultipartForm(uploadMemoryBytes); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) { // F73767
			jsonError(w, fmt.Sprintf("upload is too large: at most %d MB per file and 100 MB in one request", maxUploadFileSize>>20), http.StatusRequestEntityTooLarge)
			return
		}
		jsonError(w, "parse form: "+err.Error(), http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()
	dir := r.FormValue("path")
	if dir == "" {
		dir = "."
	}

	// Reject an oversized file before any file of the request is written, so
	// a 400 never leaves part of the upload on disk (F426).
	for _, fHeaders := range r.MultipartForm.File {
		for _, fh := range fHeaders {
			if fh.Size > maxUploadFileSize {
				jsonError(w, fmt.Sprintf("file %q exceeds maximum size of %d MB", fh.Filename, maxUploadFileSize>>20), http.StatusBadRequest)
				return
			}
		}
	}
	uploaded := []string{}
	for _, fHeaders := range r.MultipartForm.File {
		for _, fh := range fHeaders {
			relPath := filepath.Join(dir, filepath.Base(fh.Filename))
			replaces := existedBefore(root, relPath)
			src, err := fh.Open()
			if err == nil {
				_, err = filemanager.SaveUpload(root, relPath, src)
				src.Close()
			}
			if err != nil {
				// A file that was not saved must not be reported as uploaded
				// (F425); name what was already written before the failure.
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]any{
					"error": fmt.Sprintf("upload %q failed: %v", relPath, err),
					"files": uploaded,
				})
				return
			}
			uploaded = append(uploaded, relPath)
			if replaces {
				h.deps.RecordAudit(r, "file.overwrite", domain+": "+relPath, true)
			}
		}
	}
	jsonResponse(w, map[string]any{"status": "uploaded", "files": uploaded})
}

func (h *Handler) DiskUsage(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	root, ok := h.authorizedDomainRoot(w, r, domain, "file.disk_usage")
	if !ok {
		return
	}
	bytes, err := filemanager.DiskUsageContext(r.Context(), root)
	if err != nil {
		if r.Context().Err() != nil {
			return // the client is gone; nobody is left to read an answer
		}
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{
		"domain": domain, "bytes": bytes, "human": formatBytes(bytes), "root": root,
	})
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

// ── Cron handlers ──

func (h *Handler) CronList(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	jobs, err := cronjob.List()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if jobs == nil {
		jobs = []cronjob.Job{}
	}
	limit, offset := h.deps.ParsePagination(r)
	items, total := paginate(jobs, limit, offset)
	jsonResponse(w, PaginatedResponse[cronjob.Job]{
		Items: items, Total: total, Limit: limit, Offset: offset,
	})
}

func (h *Handler) CronAdd(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var job cronjob.Job
	if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if job.Schedule == "" || job.Command == "" {
		jsonError(w, "schedule and command are required", http.StatusBadRequest)
		return
	}
	if err := cronjob.Add(job); err != nil {
		h.deps.RecordAudit(r, "cron.add", job.Schedule+" "+job.Command+": "+err.Error(), false)
		status := http.StatusInternalServerError
		if errors.Is(err, cronjob.ErrInvalidJob) {
			status = http.StatusBadRequest
		}
		jsonError(w, err.Error(), status)
		return
	}
	h.deps.RecordAudit(r, "cron.add", job.Schedule+" "+job.Command, true)
	h.deps.LogInfo("cron job added", "schedule", job.Schedule, "command", job.Command)
	jsonResponse(w, map[string]string{"status": "added"})
}

func (h *Handler) CronDelete(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Schedule string `json:"schedule"`
		Command  string `json:"command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	removed := cronjob.DomainsOf(req.Schedule, req.Command)
	if err := cronjob.Remove(req.Schedule, req.Command); err != nil {
		h.deps.RecordAudit(r, "cron.delete", req.Schedule+" "+req.Command+": "+err.Error(), false)
		status := http.StatusInternalServerError
		if errors.Is(err, cronjob.ErrJobNotFound) {
			status = http.StatusNotFound
		}
		jsonError(w, err.Error(), status)
		return
	}
	// The job is gone; its monitor history must not outlive it (F53603).
	// A same-command job left on the domain under another schedule keeps it.
	if mon := h.deps.CronMonitor(); mon != nil && len(removed) > 0 {
		remaining, _ := cronjob.List()
		for _, domain := range removed {
			still := false
			for _, j := range remaining {
				if j.Domain == domain && j.Command == strings.TrimSpace(req.Command) {
					still = true
				}
			}
			if !still && domain != "" {
				mon.ClearHistory(domain, strings.TrimSpace(req.Command))
			}
		}
	}
	h.deps.RecordAudit(r, "cron.delete", req.Schedule+" "+req.Command, true)
	jsonResponse(w, map[string]string{"status": "removed"})
}

// ── Exported helpers for admin package compat ──

// AppFileTargetName is exported for the admin adapter.
func AppFileTargetName(target string) (string, bool) { return appFileTargetName(target) }

// AppSFTPIdentity generates an SFTP identity from an app name.
func AppSFTPIdentity(appName string) string {
	appName = strings.TrimSpace(strings.ToLower(appName))
	appName = strings.ReplaceAll(appName, "_", "--u--")
	return "app-" + appName + ".uwas.local"
}

// AppSFTPTargetName resolves an SFTP target to an app name.
func AppSFTPTargetName(target string) (string, bool) {
	target = strings.TrimSpace(target)
	if appName, ok := appFileTargetName(target); ok {
		return appName, true
	}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "app-") && strings.HasSuffix(lower, ".uwas.local") {
		name := strings.TrimSuffix(strings.TrimPrefix(lower, "app-"), ".uwas.local")
		name = strings.ReplaceAll(name, "--u--", "_")
		if name != "" {
			return name, true
		}
	}
	return "", false
}

// FormatBytes is exported for the admin adapter.
func FormatBytes(b int64) string { return formatBytes(b) }

// ResolveDomainRoot resolves a domain or app: prefix to a filesystem root.
// Exported for the admin adapter's domainRootForFiles method.
func ResolveDomainRoot(deps Deps, domain string) (string, error) {
	h := &Handler{deps: deps}
	return h.domainRootForFiles(domain)
}

// ResolveSiteUserRoot resolves an SFTP/terminal domain or app identity to a root.
// Exported for the admin adapter's siteUserRoot method.
func ResolveSiteUserRoot(deps Deps, domain string) (string, error) {
	if appName, ok := AppSFTPTargetName(domain); ok {
		h := &Handler{deps: deps}
		return h.appRootForFiles(appName)
	}
	h := &Handler{deps: deps}
	root, err := h.domainRootForFiles(domain)
	if err != nil {
		return "", err
	}
	if root != "" {
		return root, nil
	}
	return domainrootFallback("/var/www", domain), nil
}

func domainrootFallback(webRoot, host string) string {
	// Inline implementation to avoid importing domainroot for one function.
	// Mirrors domainroot.Fallback's safety contract: traversal and separator
	// characters are rejected (returning "" so handlers answer 404), because
	// the result feeds SFTP chroots and SSH-key paths. This function is only
	// ever called with hosts Fallback itself rejected, so the decision must
	// match exactly.
	host = strings.TrimSpace(host)
	if host == "" || strings.Contains(host, "..") || strings.ContainsAny(host, `/\:`) {
		return ""
	}
	return webRoot + "/" + host
}

// AuthorizedDomainRoot checks permissions and returns the domain root.
// Exported for the admin adapter.
func (h *Handler) AuthorizedDomainRoot(w http.ResponseWriter, r *http.Request, domain, action string) (string, bool) {
	return h.authorizedDomainRoot(w, r, domain, action)
}

// sameConfiguredHost reports whether the {domain} path value names the
// configured domain host. Access to the route is decided on the canonical
// spelling of the host (case, a trailing dot, a Unicode name and its punycode
// form: CanManageDomain), so the lookup that picks the root must use the same
// equivalence. An exact comparison missed the configured domain for any other
// spelling and the file manager worked, and created directories, under
// <web_root>/<spelling>/public_html instead of the domain's root (F13400).
func sameConfiguredHost(configured, requested string) bool {
	if configured == requested {
		return true
	}
	c := config.CanonicalHost(configured)
	return c != "" && c == config.CanonicalHost(requested)
}
