package backup

import (
	"os"
	"path/filepath"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/migrate"
)

// Seams for tests.
var (
	giveSiteToWebAccount = migrate.GiveTreeToWebAccount
	siteOwnedByRoot      = OwnedByRoot
)

// firstMissing returns the topmost directory of dir that does not exist yet, ""
// when dir exists.
func firstMissing(dir string) string {
	missing := ""
	for {
		if _, err := os.Lstat(dir); err == nil {
			return missing
		}
		missing = dir
		parent := filepath.Dir(dir)
		if parent == dir {
			return missing
		}
		dir = parent
	}
}

// handOverNewSites gives the PHP sites that a full restore created to the
// account PHP runs as. Restored files take the owner of their directory, but on
// a new server, which is what a full restore is for, there is none to take:
// everything stayed root's, PHP could not read wp-config.php and each WordPress
// site answered 500. created holds the directories the restore made. Sites that
// were there before keep their owners.
func (m *BackupManager) handOverNewSites(configPath string, created map[string]bool) {
	if len(created) == 0 || geteuidFn() != 0 {
		return
	}
	cfg, err := config.Load(configPath) // as restored
	if err != nil {
		m.logger.Warn("backup restore: the restored configuration cannot be read, the new sites stay root's", "error", err)
		return
	}
	for _, d := range cfg.Domains {
		if d.Root == "" || (d.Type != "php" && d.PHP.FPMAddress == "") {
			continue
		}
		for dir := range created {
			if !IsInsideDir(d.Root, dir) || !siteOwnedByRoot(d.Root) {
				continue
			}
			if err := giveSiteToWebAccount(d.Root); err != nil {
				m.logger.Warn("backup restore: the site stays root's, PHP may not be able to read it", "domain", d.Host, "path", d.Root, "error", err)
			}
			break
		}
	}
}
