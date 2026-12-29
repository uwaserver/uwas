// Package backup provides admin API handlers for backup management:
// list, create, domain backup, restore, delete, schedule get/put.
package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/database"
	"github.com/uwaserver/uwas/internal/webhook"
)

// Deps is the interface the sub-package needs from the admin Server.
type Deps interface {
	RequireAdmin(w http.ResponseWriter, r *http.Request) bool
	RequirePin(w http.ResponseWriter, r *http.Request) bool
	RecordAudit(r *http.Request, action, detail string, success bool)
	ParsePagination(r *http.Request) (limit, offset int)
	BackupManager() *backup.BackupManager
	WebhookFire(event webhook.EventType, payload map[string]any)
	// Config domain root lookup
	DomainRoot(domain string) (root string, found bool)
}

// Handler holds backup admin API handlers.
type Handler struct {
	deps Deps

	// scheduleMu serializes SchedulePut: each request applies the schedule
	// in memory and then persists it, and two overlapping requests could
	// otherwise persist in the opposite order they applied, leaving the
	// config (used at the next start) different from the live schedule
	// (F69500).
	scheduleMu sync.Mutex
}

// New creates a backup Handler.
func New(deps Deps) *Handler {
	return &Handler{deps: deps}
}

// jsonEncode writes v as JSON to w, logging on write failure so truncated
// responses never silently corrupt client state.
func jsonEncode(w http.ResponseWriter, v any) {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "[WARN] admin/backup: JSON write failed: %v\n", err)
	}
}
func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	jsonEncode(w, data)
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	jsonEncode(w, map[string]string{"error": msg})
}

// PaginatedResponse wraps a list response with pagination metadata.
type PaginatedResponse[T any] struct {
	Items  []T `json:"items"`
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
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

// errStatus maps a manager error to its HTTP status: a bad provider or an
// archive the endpoint cannot restore is the caller's (400), a missing archive
// is 404, anything else is a server fault (F63002).
func errStatus(err error) int {
	switch {
	case errors.Is(err, backup.ErrBadRequest):
		return http.StatusBadRequest
	case errors.Is(err, backup.ErrNotFound):
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// List returns all backups with pagination.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.BackupManager()
	if mgr == nil {
		jsonError(w, "backup not enabled", http.StatusNotImplemented)
		return
	}
	backups, errs := mgr.ListBackupsReport()
	if backups == nil {
		backups = make([]backup.BackupInfo, 0)
	}
	limit, offset := h.deps.ParsePagination(r)
	backups, total := paginate(backups, limit, offset)
	jsonResponse(w, struct {
		PaginatedResponse[backup.BackupInfo]
		// Errors gives, per provider, why its backups are not in the list.
		Errors map[string]string `json:"errors,omitempty"`
	}{PaginatedResponse[backup.BackupInfo]{
		Items: backups, Total: total, Limit: limit, Offset: offset,
	}, errs})
}

// Create triggers a full server backup.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.BackupManager()
	if mgr == nil {
		h.deps.RecordAudit(r, "backup.create", "backup not enabled", false)
		jsonError(w, "backup not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req struct {
		Provider string `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Provider == "" {
		req.Provider = "local"
	}

	info, err := mgr.CreateBackup(req.Provider)
	if err != nil {
		h.deps.RecordAudit(r, "backup.create", "provider: "+req.Provider+", error: "+err.Error(), false)
		code := errStatus(err)
		// A request naming no such provider backed nothing up and failed no backup.
		if code >= http.StatusInternalServerError {
			h.deps.WebhookFire(webhook.EventBackupFailed, map[string]any{
				"provider": req.Provider,
				"error":    err.Error(),
			})
		}
		jsonError(w, err.Error(), code)
		return
	}
	detail := "provider: " + req.Provider
	if len(info.Warnings) > 0 {
		detail += ", incomplete: " + strings.Join(info.Warnings, "; ")
	}
	h.deps.RecordAudit(r, "backup.create", detail, true)
	h.deps.WebhookFire(webhook.EventBackupCompleted, map[string]any{
		"provider": req.Provider,
		"name":     info.Name,
		"size":     info.Size,
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	jsonEncode(w, info)
}

// DomainBackup creates a single-domain backup (files + database).
func (h *Handler) DomainBackup(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.BackupManager()
	if mgr == nil {
		jsonError(w, "backup not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Domain   string `json:"domain"`
		Provider string `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Domain == "" {
		jsonError(w, "domain is required", http.StatusBadRequest)
		return
	}
	if req.Provider == "" {
		req.Provider = "local"
	}

	webRoot, found := h.deps.DomainRoot(req.Domain)
	if !found {
		h.deps.RecordAudit(r, "backup.domain", req.Domain+": unknown domain", false)
		jsonError(w, "unknown domain: "+req.Domain, http.StatusNotFound)
		return
	}

	// Try to detect DB name from wp-config.php
	var dbName, container string
	wpConfig := wpConfigPath(webRoot)
	data, err := readWPConfig(wpConfig)
	if err != nil {
		h.deps.RecordAudit(r, "backup.domain", req.Domain+": "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if data != nil {
		var unresolved bool
		if dbName, unresolved = wpConfigDBName(string(data)); unresolved {
			h.deps.RecordAudit(r, "backup.domain", req.Domain+": DB_NAME in wp-config.php is not a string literal", false)
			jsonError(w, "cannot determine DB_NAME from wp-config.php (not a string literal); database would be missing from the backup", http.StatusUnprocessableEntity)
			return
		}
		// The database may be in a UWAS container, or on a server of its own. The
		// local server was asked for it all the same, which failed, or answered
		// with another site's database of that name (F73550).
		if dbHost, unresolved := wpConfigDefine(string(data), "DB_HOST"); dbName != "" && !unresolved {
			c, native := locateSiteDatabase(dbHost)
			container = c.Name
			if container == "" && !native && os.Getenv("UWAS_DB_HOST") == "" {
				msg := "the site's database is on " + dbHost + ", which UWAS cannot back up; it would be missing from the backup"
				h.deps.RecordAudit(r, "backup.domain", req.Domain+": "+msg, false)
				jsonError(w, msg, http.StatusUnprocessableEntity)
				return
			}
		}
	}

	info, err := mgr.CreateDomainBackupFrom(req.Domain, webRoot, container, dbName, req.Provider)
	if err != nil {
		h.deps.RecordAudit(r, "backup.domain", req.Domain+": "+err.Error(), false)
		jsonError(w, err.Error(), errStatus(err))
		return
	}
	h.deps.RecordAudit(r, "backup.domain", req.Domain, true)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	jsonEncode(w, info)
}

// wpConfigPath returns the wp-config.php the WordPress in root loads. Like
// wp-load.php it falls back to the parent directory, unless that is a WordPress
// of its own; the backup used to leave out such a site's database (F73045).
func wpConfigPath(root string) string {
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	inRoot := filepath.Join(root, "wp-config.php")
	parent := filepath.Dir(filepath.Clean(root))
	above := filepath.Join(parent, "wp-config.php")
	if !exists(inRoot) && exists(filepath.Join(root, "wp-load.php")) &&
		exists(above) && !exists(filepath.Join(parent, "wp-settings.php")) {
		return above
	}
	return inRoot
}

// maxWPConfigSize bounds the wp-config.php read; real files are a few KiB.
const maxWPConfigSize = 1 << 20

// readWPConfig reads the tenant-controlled wp-config.php without following a
// symlink (which would dump another site's database into this archive) and
// without opening anything but a regular file (a FIFO blocks open forever).
// A missing file returns nil, nil; other open/read errors are ignored as before.
func readWPConfig(path string) ([]byte, error) {
	li, err := os.Lstat(path)
	if err != nil {
		return nil, nil
	}
	if !li.Mode().IsRegular() {
		return nil, fmt.Errorf("wp-config.php is not a regular file; refusing to read it")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !os.SameFile(li, fi) {
		return nil, fmt.Errorf("wp-config.php changed while being read")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxWPConfigSize+1))
	if err != nil {
		return nil, nil
	}
	if len(data) > maxWPConfigSize {
		return nil, fmt.Errorf("wp-config.php is larger than %d bytes", maxWPConfigSize)
	}
	return data, nil
}

var (
	wpBlockCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	wpLineCommentRe  = regexp.MustCompile(`(?m)^\s*(//|#).*$`)
)

// locateSiteDatabase is a var so that tests need no docker.
var locateSiteDatabase = database.LocateSiteDatabase

// wpConfigDBName returns the DB_NAME PHP would use; see wpConfigDefine.
func wpConfigDBName(src string) (name string, unresolved bool) {
	return wpConfigDefine(src, "DB_NAME")
}

// wpConfigDefine returns the value PHP would use for key: the first define()
// outside comments, with either quote style. unresolved reports a live define
// whose value is not a string literal (e.g. getenv()), which can't be resolved.
func wpConfigDefine(src, key string) (value string, unresolved bool) {
	src = wpBlockCommentRe.ReplaceAllString(src, "")
	src = wpLineCommentRe.ReplaceAllString(src, "")
	start := `define\s*\(\s*['"]` + regexp.QuoteMeta(key) + `['"]\s*,`
	loc := regexp.MustCompile(start).FindStringIndex(src)
	if loc == nil {
		return "", false
	}
	m := regexp.MustCompile(start + `\s*(?:'([^']*)'|"([^"]*)")\s*\)`).FindStringSubmatchIndex(src)
	if m == nil || m[0] != loc[0] {
		return "", true
	}
	return src[max(m[2], m[4]):max(m[3], m[5])], false
}

// Restore restores a backup archive. Requires PIN confirmation.
func (h *Handler) Restore(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	mgr := h.deps.BackupManager()
	if mgr == nil {
		h.deps.RecordAudit(r, "backup.restore", "backup not enabled", false)
		jsonError(w, "backup not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req struct {
		Name     string `json:"name"`
		Provider string `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		jsonError(w, "name is required", http.StatusBadRequest)
		return
	}
	if req.Provider == "" {
		req.Provider = "local"
	}

	skipped, err := mgr.RestoreBackupReport(req.Name, req.Provider)
	// The configuration comes first in the archive, so a restore that ended
	// early may have replaced it as well.
	var reloadErr error
	if err == nil || errStatus(err) == http.StatusInternalServerError {
		reloadErr = h.reloadRestored()
	}
	if reloadErr != nil {
		h.deps.RecordAudit(r, "backup.restore", "name: "+req.Name+", the restored configuration was not loaded: "+reloadErr.Error(), false)
	}
	if err != nil {
		h.deps.RecordAudit(r, "backup.restore", "name: "+req.Name+", error: "+err.Error(), false)
		jsonError(w, err.Error(), errStatus(err))
		return
	}
	detail := "name: " + req.Name
	if len(skipped) > 0 {
		detail += ", not restored: " + strings.Join(skipped, ", ")
	}
	h.deps.RecordAudit(r, "backup.restore", detail, true)
	resp := map[string]any{"status": "restored", "name": req.Name}
	if len(skipped) > 0 {
		resp["skipped"] = skipped
	}
	if reloadErr != nil {
		resp["reload_error"] = reloadErr.Error()
	}
	jsonResponse(w, resp)
}

// configReloader is implemented by Deps that can load the config file again.
// It is optional, like schedulePersister.
type configReloader interface {
	ReloadConfig() error
}

// reloadRestored puts the restored configuration into effect. Until it was
// loaded the server kept the old one in memory, and the next change made in the
// panel wrote that over the restored files (F73558).
func (h *Handler) reloadRestored() error {
	if rl, ok := h.deps.(configReloader); ok {
		return rl.ReloadConfig()
	}
	return nil
}

// Delete removes a backup archive. Requires PIN confirmation.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	mgr := h.deps.BackupManager()
	if mgr == nil {
		h.deps.RecordAudit(r, "backup.delete", "backup not enabled", false)
		jsonError(w, "backup not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		jsonError(w, "backup name required", http.StatusBadRequest)
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = "local"
	}

	if err := mgr.DeleteBackup(name, provider); err != nil {
		h.deps.RecordAudit(r, "backup.delete", "name: "+name+", error: "+err.Error(), false)
		jsonError(w, err.Error(), errStatus(err))
		return
	}
	h.deps.RecordAudit(r, "backup.delete", "name: "+name, true)
	jsonResponse(w, map[string]string{"status": "deleted", "name": name})
}

// Download streams a stored archive to the client (#125). Archives carry the
// UWAS config (API keys), TLS private keys and site databases, so it asks for
// the PIN like Restore and Delete; the path ends in /download, so the
// no-credentials guard also refuses it as a cross-site sub-resource GET.
func (h *Handler) Download(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	mgr := h.deps.BackupManager()
	if mgr == nil {
		jsonError(w, "backup not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = "local"
	}
	rc, err := mgr.OpenBackup(r.Context(), name, provider)
	if err != nil {
		h.deps.RecordAudit(r, "backup.download", "name: "+name+", error: "+err.Error(), false)
		jsonError(w, err.Error(), errStatus(err))
		return
	}
	defer rc.Close()
	h.deps.RecordAudit(r, "backup.download", "name: "+name, true)
	w.Header().Set("Content-Type", "application/gzip")
	// name passed safeBackupFilename ([A-Za-z0-9._-] only), so it needs no
	// quoting beyond the surrounding quotes.
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Header().Set("Cache-Control", "no-store")
	if f, ok := rc.(interface{ Stat() (os.FileInfo, error) }); ok {
		if fi, err := f.Stat(); err == nil {
			w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
		}
	}
	// A site archive can take longer than the admin server's WriteTimeout to
	// send; lift the deadline for this response like the log streams do.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	src := &sourceReader{r: rc}
	_, _ = io.Copy(w, src)
	if src.err != nil {
		// The provider broke off after the headers went out. Without a
		// Content-Length a normal return ends the response as if it were
		// complete, so drop the connection instead (F73012).
		panic(http.ErrAbortHandler)
	}
}

// sourceReader remembers a read error, which io.Copy does not tell apart from a
// client that left.
type sourceReader struct {
	r   io.Reader
	err error
}

func (s *sourceReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

// ScheduleGet returns the current backup schedule configuration.
func (h *Handler) ScheduleGet(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.BackupManager()
	if mgr == nil {
		jsonError(w, "backup not enabled", http.StatusNotImplemented)
		return
	}
	jsonResponse(w, mgr.ScheduleDetail())
}

// SchedulePut updates the backup schedule (interval, enabled, keep count).
func (h *Handler) SchedulePut(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.BackupManager()
	if mgr == nil {
		h.deps.RecordAudit(r, "backup.schedule", "backup not enabled", false)
		jsonError(w, "backup not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	h.scheduleMu.Lock()
	defer h.scheduleMu.Unlock()

	var req struct {
		Interval string `json:"interval"`
		Enabled  *bool  `json:"enabled"`
		Keep     int    `json:"keep"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	if req.Enabled != nil && !*req.Enabled {
		if req.Keep > 0 {
			mgr.SetKeepCount(req.Keep)
		}
		mgr.ScheduleBackup(0)
		if !h.persistSchedule(w, r, "", req.Keep) {
			return
		}
		h.deps.RecordAudit(r, "backup.schedule", "disabled", true)
		jsonResponse(w, mgr.ScheduleDetail())
		return
	}

	if req.Interval == "" {
		jsonError(w, "interval is required", http.StatusBadRequest)
		return
	}
	d, err := parseScheduleInterval(req.Interval)
	if err != nil {
		jsonError(w, "invalid interval: "+err.Error(), http.StatusBadRequest)
		return
	}
	if d < time.Minute {
		jsonError(w, "interval must be at least 1m", http.StatusBadRequest)
		return
	}

	// Apply only after validation so a rejected request changes nothing.
	if req.Keep > 0 {
		mgr.SetKeepCount(req.Keep)
	}
	mgr.ScheduleBackup(d)
	if !h.persistSchedule(w, r, d.String(), req.Keep) {
		return
	}
	h.deps.RecordAudit(r, "backup.schedule", "interval: "+d.String(), true)
	jsonResponse(w, mgr.ScheduleDetail())
}

// schedulePersister is implemented by Deps that can write the schedule back to
// the config file. It is optional so existing Deps implementations keep working.
type schedulePersister interface {
	PersistBackupSchedule(schedule string, keep int) error
}

// persistSchedule writes the applied schedule to the config so it survives a
// restart (F2022). It reports false after answering the request with an error.
func (h *Handler) persistSchedule(w http.ResponseWriter, r *http.Request, schedule string, keep int) bool {
	p, ok := h.deps.(schedulePersister)
	if !ok {
		return true
	}
	if err := p.PersistBackupSchedule(schedule, keep); err != nil {
		h.deps.RecordAudit(r, "backup.schedule", "persist failed: "+err.Error(), false)
		jsonError(w, "schedule applied but could not be persisted: "+err.Error(), http.StatusInternalServerError)
		return false
	}
	return true
}

// parseScheduleInterval accepts a Go duration or the "<N>d" day shorthand that
// ScheduleGet itself reports (e.g. "1d" for 24h), so GET → PUT round-trips.
func parseScheduleInterval(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err == nil {
		return d, nil
	}
	if n, ok := strings.CutSuffix(s, "d"); ok && n != "" {
		if days, convErr := strconv.Atoi(n); convErr == nil && days > 0 && days <= 3650 {
			return time.Duration(days) * 24 * time.Hour, nil
		}
	}
	return 0, err
}

// Ensure fmt is used (for potential future error wrapping).
var _ = fmt.Sprintf
