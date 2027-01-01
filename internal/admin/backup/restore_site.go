package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/database"
	"github.com/uwaserver/uwas/internal/migrate"
)

// siteRestoreDeps is what DomainRestore needs beyond Deps. It is optional, like
// schedulePersister.
type siteRestoreDeps interface {
	DomainHosts() []string
	CachePurgeByTag(tag string) int
}

// Seams for tests.
var (
	databaseExists  = database.DatabaseExists
	ownedByRoot     = backup.OwnedByRoot
	giveToWebServer = migrate.GiveDirToWebAccount
)

// DomainRestore puts a site backup back: the files and the database of a domain
// that is configured here. Requires PIN confirmation.
func (h *Handler) DomainRestore(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	mgr := h.deps.BackupManager()
	deps, ok := h.deps.(siteRestoreDeps)
	if mgr == nil || !ok {
		jsonError(w, "backup not enabled", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Name     string `json:"name"`
		Provider string `json:"provider"`
		// BackupFirst backs the site up as it is now, once the restore is known
		// to be possible and before it changes anything.
		BackupFirst bool `json:"backup_first"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Provider == "" {
		req.Provider = "local"
	}
	fail := func(err error, code int) {
		h.deps.RecordAudit(r, "backup.domain_restore", "name: "+req.Name+", error: "+err.Error(), false)
		jsonError(w, err.Error(), code)
	}

	hosts := slices.DeleteFunc(deps.DomainHosts(), func(host string) bool { return !backup.SiteArchiveIsFor(req.Name, host) })
	if len(hosts) != 1 {
		fail(fmt.Errorf("no domain on this server belongs to %q; add the domain first, then restore", req.Name), http.StatusBadRequest)
		return
	}
	host := hosts[0]
	root, _ := h.deps.DomainRoot(host)
	if root == "" {
		fail(fmt.Errorf("%s has no web root", host), http.StatusBadRequest)
		return
	}

	// A large site takes longer than the admin server's WriteTimeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	var refused error
	var target backup.SiteTarget
	var found backup.SiteArchive
	saved := ""
	skipped, err := mgr.RestoreSiteBackup(req.Name, req.Provider, func(a backup.SiteArchive) (backup.SiteTarget, error) {
		found = a
		if target, refused = h.siteTarget(host, root, deps.DomainHosts(), a); refused == nil && req.BackupFirst {
			saved, refused = saveSite(mgr, host, root, req.Provider)
		}
		if refused == nil {
			refused = prepareRoot(root, a.HasPHP)
		}
		return target, refused
	})
	if refused == nil {
		// Also after a failed restore: it may have replaced files.
		deps.CachePurgeByTag(cache.SiteTag(host))
	}
	if err != nil {
		code := errStatus(err)
		if refused != nil {
			code = http.StatusUnprocessableEntity
		}
		if saved != "" {
			err = fmt.Errorf("%w. The site as it was before is in %s", err, saved)
		}
		fail(err, code)
		return
	}
	if !found.HasIndex {
		removePlaceholder(root)
	}
	detail := "name: " + req.Name + ", domain: " + host
	if len(skipped) > 0 {
		detail += ", not restored: " + strings.Join(skipped, ", ")
	}
	h.deps.RecordAudit(r, "backup.domain_restore", detail, true)
	resp := map[string]any{"status": "restored", "domain": host, "root": root}
	if saved != "" {
		resp["saved_as"] = saved
	}
	if target.Dump != "" {
		resp["database"] = target.Database
	}
	if target.KeepWPConfig && found.WPConfig != nil {
		resp["kept_wp_config"] = true
	}
	if len(skipped) > 0 {
		resp["skipped"] = skipped
	}
	jsonResponse(w, resp)
}

// saveSite backs up the site as it is now and returns the archive's name.
func saveSite(mgr *backup.BackupManager, host, root, provider string) (string, error) {
	container, dbName, err := siteDatabase(root)
	if err == nil {
		var info *backup.BackupInfo
		if info, err = mgr.CreateDomainBackupFrom(host, root, container, dbName, provider); err == nil {
			return info.Name, nil
		}
	}
	return "", fmt.Errorf("the current site could not be backed up first, so nothing was restored: %w", err)
}

// siteTarget decides where the archive's content goes. The site's current
// wp-config.php names the database and stays: its password is the one that
// works now. Only a site that lost it gets the archived one back.
func (h *Handler) siteTarget(host, root string, hosts []string, a backup.SiteArchive) (backup.SiteTarget, error) {
	target := backup.SiteTarget{Root: root}
	src, err := readWPConfig(wpConfigPath(root))
	if err != nil {
		return target, err
	}
	name, unresolved := wpConfigDBName(string(src))
	target.KeepWPConfig = name != "" || unresolved
	if len(a.Dumps) == 0 {
		return target, nil
	}
	if !target.KeepWPConfig {
		src = a.WPConfig
		name, unresolved = wpConfigDBName(string(src))
	}
	dbHost, hostUnresolved := wpConfigDefine(string(src), "DB_HOST")
	if name == "" || unresolved || hostUnresolved {
		return target, errors.New("cannot determine the site's database from wp-config.php; nothing was restored")
	}
	switch strings.ToLower(name) {
	case "mysql", "information_schema", "performance_schema", "sys":
		return target, fmt.Errorf("wp-config.php names the system database %s; nothing was restored", name)
	}
	c, native := locateSiteDatabase(dbHost)
	remote := os.Getenv("UWAS_DB_HOST") != ""
	if c.Name == "" && !native && !remote {
		return target, fmt.Errorf("the site's database is on %s, which UWAS cannot restore to; nothing was restored", dbHost)
	}
	// The name comes from a file the site's owner can edit: it must not lead to
	// the database of another site.
	for _, other := range hosts {
		otherRoot, _ := h.deps.DomainRoot(other)
		if other == host || otherRoot == "" || filepath.Clean(otherRoot) == filepath.Clean(root) {
			continue
		}
		data, _ := readWPConfig(wpConfigPath(otherRoot))
		if otherDB, _ := wpConfigDBName(string(data)); otherDB != "" && strings.EqualFold(otherDB, name) {
			otherHost, _ := wpConfigDefine(string(data), "DB_HOST")
			if oc, _ := locateSiteDatabase(otherHost); oc.Name == c.Name {
				return target, fmt.Errorf("the database %s is also used by %s, which the restore would change; nothing was restored", name, other)
			}
		}
	}
	if c.Name == "" && !remote {
		if exists, err := databaseExists(name); err == nil && !exists {
			return target, fmt.Errorf("the database %s does not exist; create it on the Database page with the user and password from wp-config.php, then restore again. Nothing was restored", name)
		}
	}
	target.Dump, target.Database, target.Container = a.Dumps[0], name, c.Name
	return target, nil
}

// prepareRoot makes the web root ready for the files, which take its owner. A
// root that UWAS made for a new domain, or has to make now, is root's: PHP could
// not read its own wp-config.php in it, and the site answered 500.
func prepareRoot(root string, php bool) error {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("create web root: %w", err)
	}
	if !php || !ownedByRoot(root) {
		return nil
	}
	if err := giveToWebServer(root); err != nil {
		return fmt.Errorf("give the web root to the web server's account: %w", err)
	}
	return nil
}

// removePlaceholder removes the "Site is ready" page of a new domain, which
// would be served before the restored index.php.
func removePlaceholder(root string) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return
	}
	defer dir.Close()
	if info, err := dir.Lstat("index.html"); err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return
	}
	if data, err := dir.ReadFile("index.html"); err == nil && strings.Contains(string(data), "Site is ready. Upload your files via SFTP") {
		_ = dir.Remove("index.html")
	}
}
