package admin

import (
	"net/http"

	backupadmin "github.com/uwaserver/uwas/internal/admin/backup"
	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/domainroot"
	"github.com/uwaserver/uwas/internal/webhook"
)

// backupDeps adapts admin.Server to the backup.Deps interface.
type backupDeps struct {
	s *Server
}

func (d *backupDeps) RequireAdmin(w http.ResponseWriter, r *http.Request) bool {
	return d.s.requireAdmin(w, r)
}
func (d *backupDeps) RequirePin(w http.ResponseWriter, r *http.Request) bool {
	return d.s.requirePin(w, r)
}
func (d *backupDeps) RecordAudit(r *http.Request, action, detail string, success bool) {
	d.s.recordAuditR(r, action, detail, success)
}
func (d *backupDeps) ParsePagination(r *http.Request) (limit, offset int) {
	return parsePagination(r)
}

// ReloadConfig loads the config file again, after a restore replaced it.
func (d *backupDeps) ReloadConfig() error {
	if d.s.reloadFn == nil {
		return nil
	}
	return d.s.reloadFn()
}
func (d *backupDeps) BackupManager() *backup.BackupManager { return d.s.backupMgr }

// PersistBackupSchedule stores the interval schedule in the config. The cron
// expression is cleared because an interval PUT replaces it at runtime, and
// startup prefers a non-empty cron over the interval (F2022).
func (d *backupDeps) PersistBackupSchedule(schedule string, keep int) error {
	d.s.configMu.Lock()
	d.s.config.Global.Backup.Schedule = schedule
	d.s.config.Global.Backup.Cron = ""
	if keep > 0 {
		d.s.config.Global.Backup.Keep = keep
	}
	d.s.configMu.Unlock()
	return d.s.persistConfig()
}
func (d *backupDeps) WebhookFire(event webhook.EventType, payload map[string]any) {
	if d.s.webhookMgr != nil {
		d.s.webhookMgr.Fire(event, payload)
	}
}

// DomainHosts lists the configured domains, for a site restore.
func (d *backupDeps) DomainHosts() []string {
	d.s.configMu.RLock()
	defer d.s.configMu.RUnlock()
	hosts := make([]string, 0, len(d.s.config.Domains))
	for _, cd := range d.s.config.Domains {
		hosts = append(hosts, cd.Host)
	}
	return hosts
}
func (d *backupDeps) CachePurgeByTag(tag string) int {
	if d.s.cache == nil {
		return 0
	}
	return d.s.cache.PurgeByTag(tag)
}
func (d *backupDeps) DomainRoot(domain string) (root string, found bool) {
	var dom config.Domain
	d.s.configMu.RLock()
	for _, cd := range d.s.config.Domains {
		if cd.Host == domain {
			dom, found = cd, true
			break
		}
	}
	d.s.configMu.RUnlock()
	if !found {
		return "", false
	}
	// Resolve like the file manager and SFTP do: a proxy domain backed by a
	// standalone app keeps its files in the app WorkDir, not Domain.Root.
	var store *apps.Store
	var instances []apps.Instance
	if mgr := d.s.appsMgr; mgr != nil {
		store = mgr.Store()
		instances = mgr.Instances()
	}
	root, err := domainroot.ForDomainWithApps(dom, store, instances)
	if err != nil {
		d.s.logger.Warn("backup: domain root unresolved, using configured root", "domain", domain, "error", err)
		return dom.Root, true
	}
	return root, true
}

// backupHandler holds the backup admin handler instance.
var backupHandler *backupadmin.Handler

func (s *Server) initBackupHandler() {
	backupHandler = backupadmin.New(&backupDeps{s: s})
}

// SetBackupManager wires the backup manager.
func (s *Server) SetBackupManager(m *backup.BackupManager) { s.backupMgr = m }

// ── Thin wrappers ──

func (s *Server) handleBackupList(w http.ResponseWriter, r *http.Request) { backupHandler.List(w, r) }
func (s *Server) handleBackupCreate(w http.ResponseWriter, r *http.Request) {
	backupHandler.Create(w, r)
}
func (s *Server) handleBackupDomain(w http.ResponseWriter, r *http.Request) {
	backupHandler.DomainBackup(w, r)
}
func (s *Server) handleBackupDomainRestore(w http.ResponseWriter, r *http.Request) {
	backupHandler.DomainRestore(w, r)
}
func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	backupHandler.Restore(w, r)
}
func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	backupHandler.Download(w, r)
}
func (s *Server) handleBackupDelete(w http.ResponseWriter, r *http.Request) {
	backupHandler.Delete(w, r)
}
func (s *Server) handleBackupScheduleGet(w http.ResponseWriter, r *http.Request) {
	backupHandler.ScheduleGet(w, r)
}
func (s *Server) handleBackupSchedulePut(w http.ResponseWriter, r *http.Request) {
	backupHandler.SchedulePut(w, r)
}

// Compile-time check.
var _ backupadmin.Deps = (*backupDeps)(nil)
