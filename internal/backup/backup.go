package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/database"
	"github.com/uwaserver/uwas/internal/logger"
)

// StorageProvider is the interface every backup storage backend must implement.
type StorageProvider interface {
	Name() string
	Upload(ctx context.Context, filename string, data io.Reader) error
	Download(ctx context.Context, filename string) (io.ReadCloser, error)
	List(ctx context.Context) ([]BackupInfo, error)
	Delete(ctx context.Context, filename string) error
}

// BackupInfo describes a single backup archive.
type BackupInfo struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Created  time.Time `json:"created"`
	Provider string    `json:"provider"`
	// Warnings name what a backup just created should hold but does not.
	Warnings []string `json:"warnings,omitempty"`
	// Incomplete tells that a warning is about something that should have been
	// archived, and not only a note such as a symbolic link left out.
	Incomplete bool `json:"incomplete,omitempty"`
}

// BackupManager orchestrates creating, restoring, listing and deleting backups
// across one or more StorageProvider implementations.
type BackupManager struct {
	logger    *logger.Logger
	providers map[string]StorageProvider
	cfg       config.BackupConfig

	mu        sync.Mutex
	cancel    context.CancelFunc
	running   bool
	schedule  time.Duration
	cronExpr  string // cron expression for scheduling (e.g. "0 2 * * *")
	keepCount int
	// nextRun is when the interval schedule fires next.
	nextRun time.Time

	lastBackup time.Time // time of last successful backup

	configPath  string
	certsDir    string
	webRoot     string   // base dir for all domain web roots
	domainsDir  string   // domains.d/ config directory
	domainRoots []string // individual domain web roots to backup

	// onBackup is called after each backup attempt (scheduled or manual).
	onBackup func(info *BackupInfo, err error)
}

// osMkdirAllFn is the restore extraction loop's directory creator. It is a
// variable so tests can gate the window between containment validation and
// directory creation deterministically.
var osMkdirAllFn = os.MkdirAll

// New creates a BackupManager from the given config. It registers the
// providers that are configured (local is always available as a fallback).
func New(cfg config.BackupConfig, log *logger.Logger) *BackupManager {
	m := &BackupManager{
		logger:    log,
		providers: buildProviders(cfg),
		cfg:       cfg,
		keepCount: cfg.Keep,
	}
	if m.keepCount <= 0 {
		m.keepCount = 7
	}
	if cfg.Schedule != "" {
		if d, err := time.ParseDuration(cfg.Schedule); err == nil && d > 0 {
			m.schedule = d
		}
	}
	return m
}

// buildProviders registers the providers that cfg configures (local is always
// available as a fallback).
func buildProviders(cfg config.BackupConfig) map[string]StorageProvider {
	providers := make(map[string]StorageProvider)

	// Always register local provider.
	localPath := cfg.Local.Path
	if localPath == "" {
		localPath = "/var/lib/uwas/backups"
	}
	providers["local"] = NewLocalProvider(localPath)

	// S3 provider.
	if cfg.S3.Bucket != "" {
		providers["s3"] = NewS3Provider(
			cfg.S3.Endpoint,
			cfg.S3.Bucket,
			cfg.S3.AccessKey,
			cfg.S3.SecretKey,
			cfg.S3.Region,
		)
	}

	// SFTP provider.
	if cfg.SFTP.Host != "" {
		providers["sftp"] = NewSFTPProvider(
			cfg.SFTP.Host,
			cfg.SFTP.Port,
			cfg.SFTP.User,
			cfg.SFTP.KeyFile,
			cfg.SFTP.Password,
			cfg.SFTP.RemotePath,
			cfg.SFTP.InsecureKnownHosts,
		)
	}

	return providers
}

// Reconfigure applies a reloaded backup config: the destinations (local path,
// S3, SFTP), the default provider, the retention count and the restore size
// limits. They were fixed when the manager was built, so a moved backup
// directory or rotated S3 credentials kept being ignored until restart (F2861).
// The schedule is left alone; it has its own setters.
func (m *BackupManager) Reconfigure(cfg config.BackupConfig) {
	providers := buildProviders(cfg)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.providers = providers
	m.cfg = cfg
	if cfg.Keep > 0 {
		m.keepCount = cfg.Keep
	} else {
		m.keepCount = 7
	}
}

// provider returns the named provider under the lock Reconfigure holds.
func (m *BackupManager) provider(name string) StorageProvider {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.providers[name]
}

// defaultProvider returns the configured default provider name. The scheduler
// goroutines call it when a run fires rather than capturing the name when the
// schedule starts, so a reload that changes backup.provider is followed by the
// next scheduled backup (F2920).
func (m *BackupManager) defaultProvider() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.Provider == "" {
		return "local"
	}
	return m.cfg.Provider
}

// ApplySchedule applies a configured schedule (a cron expression, else an
// interval string such as "24h"; neither means no schedule). It restarts the
// scheduler only when the desired schedule differs from the running one, so a
// reload that leaves it alone does not reset the interval timer and starve a
// long interval (F2921).
func (m *BackupManager) ApplySchedule(cronExpr, schedule string) {
	var d time.Duration
	if cronExpr == "" && schedule != "" {
		p, err := time.ParseDuration(schedule)
		if err != nil || p <= 0 {
			// Startup ignores an unusable schedule; a reload must not turn
			// it into "stop the schedule that is running" (F3210).
			m.logger.Warn("backup schedule not applied: invalid interval, keeping current schedule", "schedule", schedule)
			return
		}
		d = p
	}
	if cronExpr != "" && nextCronRun(cronExpr).IsZero() {
		m.logger.Warn("backup schedule not applied: invalid cron expression, keeping current schedule", "cron", cronExpr)
		return
	}
	m.mu.Lock()
	var same bool
	switch {
	case cronExpr != "":
		same = m.running && m.cronExpr == cronExpr
	case d > 0:
		same = m.running && m.cronExpr == "" && m.schedule == d
	default:
		same = !m.running
	}
	m.mu.Unlock()
	if same {
		return
	}
	switch {
	case cronExpr != "":
		m.ScheduleBackupCron(cronExpr)
	default:
		m.ScheduleBackup(d)
	}
}

// SetPaths configures the config file path and certificates directory used
// when creating backups.
func (m *BackupManager) SetPaths(configPath, certsDir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.configPath = configPath
	m.certsDir = certsDir
}

// SetDomainPaths configures domain web roots and domains.d directory for backup.
func (m *BackupManager) SetDomainPaths(webRoot, domainsDir string, domainRoots []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.webRoot = webRoot
	m.domainsDir = domainsDir
	m.domainRoots = domainRoots
}

// SetOnBackup sets a callback that fires after each backup attempt.
func (m *BackupManager) SetOnBackup(fn func(info *BackupInfo, err error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onBackup = fn
}

// Provider returns the named provider, or nil.
func (m *BackupManager) Provider(name string) StorageProvider {
	return m.provider(name)
}

// ErrBadRequest matches (errors.Is) a rejection that is the caller's fault: a
// provider that does not exist, an archive the endpoint cannot restore.
// Handlers answer it with 400 rather than a server error (F63002).
var ErrBadRequest = errors.New("bad backup request")

type requestError string

func (e requestError) Error() string        { return string(e) }
func (e requestError) Is(target error) bool { return target == ErrBadRequest }

// ErrNotFound matches (errors.Is) a Restore or Delete of an archive the
// provider does not have (F63002).
var ErrNotFound = errors.New("backup not found")

func requestErrorf(format string, args ...any) error {
	return requestError(fmt.Sprintf(format, args...))
}

// CreateBackup creates a tar.gz archive containing the UWAS config file and
// the certificates directory, then uploads it via the chosen provider.
func (m *BackupManager) CreateBackup(provider string) (*BackupInfo, error) {
	m.mu.Lock()
	configPath := m.configPath
	certsDir := m.certsDir
	m.mu.Unlock()

	if configPath == "" {
		return nil, fmt.Errorf("config path not set")
	}

	p := m.provider(provider)
	if p == nil {
		return nil, requestErrorf("unknown backup provider %q", provider)
	}

	// Build the backup filename. Use nanosecond precision to avoid collisions
	// when two backup jobs run concurrently within the same second.
	ts := time.Now().UTC().Format("20060102-150405.000000000")
	filename := fmt.Sprintf("uwas-backup-%s.tar.gz", ts)

	// Snapshot mutable Manager state once so the addEntries closure does
	// not need the lock during the long tar-write.
	m.mu.Lock()
	domainsDir := m.domainsDir
	siteBase := m.webRoot
	domainRoots := make([]string, len(m.domainRoots))
	copy(domainRoots, m.domainRoots)
	m.mu.Unlock()

	// No deadline here: archiveAndUpload bounds the upload by progress, so the
	// time spent archiving does not eat the upload's budget (F9810).
	ctx := context.Background()

	// warnings is filled when a domain root could not be archived in full.
	// The archive is still uploaded (best-effort), but retention must not let
	// it displace an older complete backup, and the caller is told (F73313).
	var warnings []string
	incomplete := func(what string, err error) {
		if err != nil {
			what += ": " + err.Error()
		}
		warnings = append(warnings, what)
	}
	// notes are warnings that do not stop retention: a site could otherwise
	// fill the disk with old backups by keeping such a file (F73462).
	var notes []string

	spoolDir := m.stagingDir()
	size, err := archiveAndUpload(ctx, p, spoolDir, filename, func(tw *tar.Writer) error {
		// Config file (top-level uwas.yaml).
		if err := addFileToTar(tw, configPath, "config/"+filepath.Base(configPath)); err != nil {
			return fmt.Errorf("add config to archive: %w", err)
		}
		if !m.addConfigFiles(tw, configPath, domainsDir) {
			incomplete("some configuration files are missing (see the log)", nil)
		}

		// domains.d/ — best-effort: log and continue if it fails, since the
		// rest of the backup is still useful.
		if domainsDir != "" {
			if info, err := os.Stat(domainsDir); err == nil && info.IsDir() {
				if err := addDirToTar(tw, domainsDir, "domains.d"); err != nil {
					m.logger.Warn("backup: failed to add domains.d", "error", err)
					incomplete("the domain configuration is incomplete", err) // F64400
				}
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				// Unreadable is not absent (F64401).
				m.logger.Warn("backup: failed to add domains.d", "error", err)
				incomplete("the domain configuration is missing", err)
			}
		}

		// Certificates directory — failure here is fatal because cert loss
		// is non-recoverable from this backup.
		if certsDir != "" {
			if info, err := os.Stat(certsDir); err == nil && info.IsDir() {
				if err := addDirToTar(tw, certsDir, "certs"); err != nil {
					return fmt.Errorf("add certs to archive: %w", err)
				}
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("add certs to archive: %w", err) // F64401
			}
		}

		// Per-domain web content — best-effort per root.
		for _, root := range domainRoots {
			if root == "" {
				continue
			}
			if info, err := os.Stat(root); err == nil && info.IsDir() {
				if err := addDirToTarWith(tw, root, "sites/"+siteArchiveDir(siteBase, root), m.logger, noteLeftOut(&notes, root)); err != nil {
					m.logger.Warn("backup: failed to add domain root", "root", root, "error", err)
					incomplete("the files of "+root+" are incomplete", err)
				}
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				m.logger.Warn("backup: failed to add domain root", "root", root, "error", err)
				incomplete("the files of "+root+" are missing", err) // F64401
			}
		}

		// MySQL/MariaDB native dump (best-effort, but never silent: a failed
		// dump would otherwise produce a DB-less backup reported as success).
		dbDump, dumpErr := newSpool(spoolDir)
		if dumpErr == nil {
			defer dbDump.discard()
			dumpErr = m.acceptReducedDump(dumpAllDatabasesFunc(dbDump.File), &notes)
		}
		if dumpErr != nil {
			m.logger.Warn("backup: database dump failed, backup will not contain databases", "error", dumpErr)
			// No client installed is the files-only host. A client that ran and
			// failed (server down, bad credentials) left a DB-less backup that
			// must not displace an older one holding the databases (F63000).
			if !errors.Is(dumpErr, exec.ErrNotFound) {
				incomplete("the MySQL/MariaDB databases are missing", dumpErr)
			}
		}
		if dumpErr == nil {
			// A write failure here corrupts the whole tar stream (every later
			// entry desyncs), so abort instead of shipping a truncated archive
			// reported as success.
			if err := dbDump.addToTar(tw, "databases/native-all-databases.sql"); err != nil {
				return fmt.Errorf("write DB dump to tar: %w", err)
			}
		}

		// Docker container DB dumps (best-effort per container). A container
		// that could not be dumped leaves a backup without its databases, which
		// must not displace an older one holding them (F64600).
		if dockerDumpFn != nil {
			dockerDumps, dockerErr := dockerDumpFn()
			if dockerErr != nil {
				m.logger.Warn("backup: docker database dump incomplete", "error", dockerErr)
				incomplete("not all Docker databases are included", dockerErr)
			}
			for name, dump := range dockerDumps {
				if err := m.addDockerDump(tw, spoolDir, name, dump, incomplete); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	m.logger.Info("backup created", "name", filename, "provider", provider, "size", size)

	// Track last backup time.
	m.mu.Lock()
	m.lastBackup = time.Now().UTC()
	m.mu.Unlock()

	// Prune old backups — unless this one is missing site content, in which
	// case the older complete backups are worth more than the retention count.
	if len(warnings) > 0 {
		m.logger.Warn("backup: skipping retention because the backup is incomplete (a domain root or the database dump is missing)", "name", filename)
	} else {
		m.pruneOld(provider)
	}

	return &BackupInfo{
		Name:     filename,
		Size:     size,
		Created:  time.Now().UTC(),
		Provider: provider,
		Warnings: append(warnings, notes...),

		Incomplete: len(warnings) > 0,
	}, nil
}

// RestoreBackup downloads a backup archive from the provider and extracts its
// contents: config goes to configPath, certs go to certsDir.
func (m *BackupManager) RestoreBackup(name, provider string) error {
	_, err := m.RestoreBackupReport(name, provider)
	return err
}

// maxSkippedNamed bounds the entries a restore names as skipped.
const maxSkippedNamed = 20

// RestoreBackupReport is RestoreBackup that also names what the archive holds
// but the restore left out: a restore without the databases must not read like
// a complete one (F73312).
func (m *BackupManager) RestoreBackupReport(name, provider string) (skipped []string, err error) {
	return collectSkipped(func(skip func(string)) error {
		return m.restoreBackup(name, provider, skip, nil)
	})
}

// collectSkipped runs a restore and gathers what it names as left out.
func collectSkipped(restore func(skip func(string)) error) (skipped []string, err error) {
	more := 0
	err = restore(func(what string) {
		if len(skipped) < maxSkippedNamed {
			skipped = append(skipped, what)
		} else {
			more++
		}
	})
	if more > 0 {
		skipped = append(skipped, fmt.Sprintf("and %d more (see the log)", more))
	}
	return skipped, err
}

// restoreBackup restores a full backup or, with plan, a site archive
// (see RestoreSiteBackup).
func (m *BackupManager) restoreBackup(name, provider string, skip func(string), plan func(SiteArchive) (SiteTarget, error)) error {
	m.mu.Lock()
	configPath := m.configPath
	certsDir := m.certsDir
	domainsDir := m.domainsDir
	webRoot := m.webRoot
	domainRoots := slices.Clone(m.domainRoots)
	m.mu.Unlock()

	if configPath == "" && plan == nil {
		return fmt.Errorf("config path not set")
	}

	// Domain archives (uwas-domain-*) use a different layout: config/<domain>.yaml
	// holds the domain YAML, not the main uwas.yaml. Restoring one here would
	// overwrite the main config with a domain config and restore nothing else.
	if plan == nil && strings.HasPrefix(filepath.Base(name), "uwas-domain-") {
		return requestErrorf("domain backups cannot be restored through this endpoint")
	}

	p := m.provider(provider)
	if p == nil {
		return requestErrorf("unknown backup provider %q", provider)
	}

	// Idle-based, not absolute: a large archive that keeps streaming must not
	// be cut off at a fixed time (F9810).
	ctx, touch, hold, cancel := newIdleContext(context.Background(), opIdleTimeout)
	defer cancel()

	body, err := p.Download(ctx, name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("download backup: %w: %w", ErrNotFound, err)
		}
		return fmt.Errorf("download backup: %w", err)
	}
	defer body.Close()
	var rc io.Reader = &progressReader{r: body, touch: touch}

	// Set default limits.
	m.mu.Lock()
	cfgMaxFile, cfgMaxTotal := m.cfg.MaxFileSize, m.cfg.MaxTotalSize
	m.mu.Unlock()
	maxFileSize := cfgMaxFile
	if maxFileSize <= 0 {
		maxFileSize = 500 * 1 << 20 // 500MB
	}
	maxTotalSize := cfgMaxTotal
	if maxTotalSize <= 0 {
		maxTotalSize = 10 << 30 // 10GB
	}

	var site SiteTarget
	if plan != nil {
		file, target, err := m.openSiteArchive(rc, maxTotalSize, plan)
		if err != nil {
			return err
		}
		defer file.discard()
		rc, site = file, target
	}

	gr, err := gzip.NewReader(rc)
	if err != nil {
		return fmt.Errorf("gzip reader: %w", err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	var totalRead int64
	var oversized []string
	newSites := map[string]bool{} // directories made for site content
	if plan == nil {
		// Also when the restore ends early: what is there has to work.
		defer func() { m.handOverNewSites(configPath, newSites) }()
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar: %w", err)
		}
		// Reject only if a non-empty entry would push totalRead past the
		// inclusive maxTotalSize cap (F72711).
		if totalRead > maxTotalSize {
			return fmt.Errorf("backup exceeds max total size limit (%d bytes)", maxTotalSize)
		}

		// Determine output path from the archive entry name.
		var outPath string
		var restoreBase string
		// Site content belongs to the tenants; everything else is UWAS's own.
		tenantTree := false
		switch {
		case plan != nil:
			rel, ok := strings.CutPrefix(hdr.Name, "site/")
			if !ok {
				if db, isDump := siteDumpName(hdr); isDump && db == site.Dump {
					if err := m.restoreSiteDump(tr, site); err != nil {
						return err
					}
					totalRead += hdr.Size
				} else if !strings.HasPrefix(hdr.Name, "config/") { // the domain keeps its settings
					skip(hdr.Name)
				}
				continue
			}
			if rel == "" || (site.KeepWPConfig && filepath.Clean(rel) == "wp-config.php") {
				continue
			}
			restoreBase = site.Root
			tenantTree = true
			if outPath, ok = safeRestorePath(restoreBase, rel); !ok {
				m.logger.Warn("backup restore: entry rejected as unsafe, not restored",
					"name", hdr.Name)
				skip(hdr.Name + " (unsafe path)")
				continue
			}
		case strings.HasPrefix(hdr.Name, "config/"):
			rel := strings.TrimPrefix(hdr.Name, "config/")
			if rel == "" {
				continue
			}
			// A missing config file is what a restore is for: only a directory
			// is a base of its own (F73105).
			configBase := filepath.Dir(configPath)
			if info, err := os.Stat(configPath); err == nil && info.IsDir() {
				configBase = configPath
			}
			restoreBase = configBase
			var ok bool
			outPath, ok = safeRestorePath(configBase, rel)
			if !ok {
				m.logger.Warn("backup restore: entry rejected as unsafe, not restored",
					"name", hdr.Name)
				skip(hdr.Name + " (unsafe path)")
				continue
			}
		case strings.HasPrefix(hdr.Name, "domains.d/"):
			if domainsDir == "" {
				continue
			}
			rel := strings.TrimPrefix(hdr.Name, "domains.d/")
			if rel == "" {
				continue
			}
			restoreBase = domainsDir
			var ok bool
			outPath, ok = safeRestorePath(domainsDir, rel)
			if !ok {
				// Say so. A silently dropped entry means the operator is
				// told the restore succeeded while files are missing.
				m.logger.Warn("backup restore: entry rejected as unsafe, not restored",
					"name", hdr.Name)
				skip(hdr.Name + " (unsafe path)")
				continue
			}
		case strings.HasPrefix(hdr.Name, "certs/"):
			if certsDir == "" {
				continue
			}
			rel := strings.TrimPrefix(hdr.Name, "certs/")
			if rel == "" {
				continue
			}
			restoreBase = certsDir
			var ok bool
			outPath, ok = safeRestorePath(certsDir, rel)
			if !ok {
				// Say so. A silently dropped entry means the operator is
				// told the restore succeeded while files are missing.
				m.logger.Warn("backup restore: entry rejected as unsafe, not restored",
					"name", hdr.Name)
				skip(hdr.Name + " (unsafe path)")
				continue
			}
		case strings.HasPrefix(hdr.Name, "sites/"):
			// Restore domain web content to web root, or to the configured
			// root outside it that the entry was archived from (F73106).
			rel := strings.TrimPrefix(hdr.Name, "sites/")
			restoreBase = webRoot
			if strings.HasPrefix(rel, externalSites) {
				if root, sub := externalSiteRoot(webRoot, domainRoots, rel); root != "" {
					restoreBase, rel = root, sub
				} else {
					m.logger.Warn("backup restore: the entry's site root is not configured, restoring it below web_root", "name", hdr.Name)
				}
			}
			if restoreBase == "" || rel == "" {
				continue
			}
			tenantTree = true
			var ok bool
			outPath, ok = safeRestorePath(restoreBase, rel)
			if !ok {
				// Say so. A silently dropped entry means the operator is
				// told the restore succeeded while files are missing.
				m.logger.Warn("backup restore: entry rejected as unsafe, not restored",
					"name", hdr.Name)
				skip(hdr.Name + " (unsafe path)")
				continue
			}
		case hdr.Name == "databases/all-databases.sql" || hdr.Name == "databases/native-all-databases.sql":
			// Import database dump via mysql
			if hdr.Typeflag != tar.TypeDir {
				// A dump has no size limit of its own: one over 2 GB was backed
				// up but could never be restored (F73553). It is spooled, so a
				// broken archive is noticed before anything is imported.
				if hdr.Size > maxTotalSize-totalRead {
					return fmt.Errorf("backup exceeds max total size limit (%d bytes); raise global.backup.max_total_size", maxTotalSize)
				}
				dump, err := newSpool(m.stagingDir())
				if err != nil {
					return fmt.Errorf("restore database: %w", err)
				}
				defer dump.discard()
				n, err := io.Copy(dump, tr)
				totalRead += n
				if err == nil {
					_, err = dump.Seek(0, io.SeekStart)
				}
				if err != nil {
					return fmt.Errorf("read database dump from backup: %w", err)
				}
				if n > 0 {
					// Nothing is read while the client works, however long it
					// takes; the download is not stalled (F72924).
					hold()
					err := importDatabaseDumpFunc(dump, m.logger)
					touch()
					if errors.Is(err, errNoImportClient) {
						skip(hdr.Name + " (no MySQL/MariaDB client on this server)")
					} else if err != nil {
						return fmt.Errorf("restore database: %w", err)
					}
				}
			}
			continue
		case strings.HasPrefix(hdr.Name, "databases/docker-"):
			// Docker container dumps are written by CreateBackup but automatic
			// restore is not supported (the target container may not exist);
			// warn instead of silently dropping them.
			m.logger.Warn("backup restore: skipping docker DB dump, import it into the container manually", "name", hdr.Name)
			skip(hdr.Name + " (import it into the container by hand)")
			continue
		default:
			continue
		}

		if tenantTree && plan == nil {
			dir := outPath
			if hdr.Typeflag != tar.TypeDir {
				dir = filepath.Dir(outPath)
			}
			if made := firstMissing(dir); made != "" {
				newSites[made] = true
			}
		}

		if hdr.Typeflag == tar.TypeDir {
			if tenantTree {
				if err := mkdirAllOwned(os.MkdirAll, outPath, 0755); err != nil {
					return err
				}
			} else if err := os.MkdirAll(outPath, 0755); err != nil {
				return err
			}
			continue
		}

		// Only regular files are restored. Symlinks/hardlinks/devices from an
		// untrusted archive are skipped (recreating them would either escape the
		// restore root or silently produce an empty file).
		// '\x00' is the legacy regular-file flag (deprecated tar.TypeRegA).
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != '\x00' {
			m.logger.Warn("backup restore: skipping non-regular entry", "name", hdr.Name, "type", string(rune(hdr.Typeflag)))
			skip(hdr.Name + " (not a regular file)")
			continue
		}

		// One such file must not cost the sites after it and the databases, which
		// come last. It is left out and reported at the end (F73460).
		if hdr.Size > maxFileSize {
			m.logger.Warn("backup restore: file exceeds the size limit, not restored", "name", hdr.Name, "size", hdr.Size, "limit", maxFileSize)
			oversized = append(oversized, hdr.Name)
			continue
		}

		// Write file with size limit.
		if tenantTree {
			if err := mkdirAllOwned(osMkdirAllFn, filepath.Dir(outPath), 0755); err != nil {
				return err
			}
		} else if err := osMkdirAllFn(filepath.Dir(outPath), 0755); err != nil {
			return err
		}
		// safeRestorePath validated containment before this directory chain
		// existed, so not-yet-existing components were checked only as a
		// missing suffix. A writer with access to the restore root (a web
		// root is tenant file space) can swap one of those components for a
		// symlink between validation and creation, and MkdirAll follows it.
		// Everything exists now, so re-run the containment check with every
		// component resolved for real.
		outReal, rerr := resolveExistingPrefix(outPath)
		if rerr != nil {
			return fmt.Errorf("re-validate %s: %w", outPath, rerr)
		}
		baseReal, berr := resolveExistingPrefix(restoreBase)
		if berr != nil {
			return fmt.Errorf("re-validate base %s: %w", restoreBase, berr)
		}
		if !IsInsideDir(outReal, baseReal) {
			m.logger.Warn("backup restore: entry rejected after directory creation: escaped restore root",
				"name", hdr.Name)
			skip(hdr.Name + " (unsafe path)")
			continue
		}
		// Sanitize file permissions from untrusted archive: strip SUID/SGID, cap at 0755
		mode := os.FileMode(hdr.Mode) & 0o755
		mode &^= os.ModeSetuid | os.ModeSetgid | os.ModeSticky
		// A root UWAS must not turn tenant files into root's: the replaced
		// file keeps its owner, a new one takes its directory's (F43001).
		var ownUID, ownGID int
		var handOver bool
		if tenantTree {
			if pinfo, perr := os.Stat(filepath.Dir(outPath)); perr == nil {
				ownUID, ownGID, handOver = tenantOwner(pinfo)
			}
		}
		// A new file in a handed-over tree is read by the site's PHP account
		// through the tree's group (F42700); an archived owner-only mode such as
		// wp-config.php's 0600 would lock that account out of its own config
		// (F44002). Replaced files keep the mode they have, below.
		if handOver && ownGID != 0 {
			mode |= 0o040
		}
		// Preserve existing permissions, as OpenFile did when replacing a file.
		if info, err := os.Stat(outPath); err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("create %s: target is not a regular file", outPath)
			}
			mode = info.Mode().Perm()
			if tenantTree {
				if u, g, ok := tenantOwner(info); ok {
					ownUID, ownGID, handOver = u, g, true
				}
			}
		}
		f, err := os.CreateTemp(filepath.Dir(outPath), ".restore-*")
		if err != nil {
			return fmt.Errorf("create %s: %w", outPath, err)
		}
		tmp := f.Name()
		discard := func() {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
		if err := f.Chmod(mode); err != nil {
			discard()
			return fmt.Errorf("chmod %s: %w", outPath, err)
		}
		if handOver {
			if err := fchownFn(f, ownUID, ownGID); err != nil {
				m.logger.Warn("backup restore: could not keep the file's owner, it stays root's",
					"path", outPath, "error", err)
			}
		}
		// Read one byte past the tighter of maxFileSize and the remaining
		// maxTotalSize budget so an oversized entry is rejected before
		// publishing (os.Rename) rather than overwriting live files (F72711).
		remaining := maxTotalSize - totalRead
		readLimit := min(maxFileSize, remaining)
		limited := io.LimitReader(tr, readLimit+1)
		written, err := io.Copy(f, limited)
		totalRead += written
		if err != nil {
			discard()
			return fmt.Errorf("write %s: %w", outPath, err)
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("close %s: %w", outPath, err)
		}
		// Strictly greater: max_file_size and max_total_size are inclusive maxima.
		if written > maxFileSize {
			_ = os.Remove(tmp)
			return fmt.Errorf("file %s exceeds max size limit (%d bytes)", hdr.Name, maxFileSize)
		}
		if totalRead > maxTotalSize {
			_ = os.Remove(tmp)
			return fmt.Errorf("backup exceeds max total size limit (%d bytes)", maxTotalSize)
		}
		if err := os.Rename(tmp, outPath); err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("publish %s: %w", outPath, err)
		}
	}

	if n := len(oversized); n > 0 {
		names := strings.Join(oversized[:min(n, maxSkippedNamed)], ", ")
		if n > maxSkippedNamed {
			names += fmt.Sprintf(" and %d more", n-maxSkippedNamed)
		}
		return fmt.Errorf("%s exceeds max size limit (%d bytes) and was not restored, everything else was; raise global.backup.max_file_size and restore again", names, maxFileSize)
	}
	m.logger.Info("backup restored", "name", name, "provider", provider)
	return nil
}

// listBackupsTimeout bounds one provider's List call inside ListBackups. The
// dashboard gives up on the whole answer after 30 seconds.
var listBackupsTimeout = 20 * time.Second

// ListBackups returns backup info from all registered providers. Each
// provider gets its own deadline: a hung remote target must not use up the
// budget of the providers listed after it.
func (m *BackupManager) ListBackups() []BackupInfo {
	all, _ := m.ListBackupsReport()
	return all
}

// ListBackupsReport is ListBackups that also gives, per provider, why its
// backups could not be listed: an unreachable destination is not an empty one
// (F73314). The providers are asked at the same time, so a hung one holds the
// answer up by no more than one listBackupsTimeout.
func (m *BackupManager) ListBackupsReport() ([]BackupInfo, map[string]string) {
	m.mu.Lock()
	providers := make([]StorageProvider, 0, len(m.providers))
	for _, p := range m.providers {
		providers = append(providers, p)
	}
	m.mu.Unlock()

	var (
		all  []BackupInfo
		errs map[string]string
		mu   sync.Mutex
		wg   sync.WaitGroup
	)
	for _, p := range providers {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), listBackupsTimeout)
			defer cancel()
			items, err := p.List(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				m.logger.Warn("list backups failed", "provider", p.Name(), "error", err)
				if errs == nil {
					errs = map[string]string{}
				}
				errs[p.Name()] = err.Error()
				return
			}
			all = append(all, items...)
		})
	}
	wg.Wait()
	sort.Slice(all, func(i, j int) bool {
		return all[i].Created.After(all[j].Created)
	})
	return all, errs
}

// OpenBackup opens a stored archive for download (#125). The caller closes the
// reader; ctx bounds remote transfers (S3/SFTP) to the client's request.
func (m *BackupManager) OpenBackup(ctx context.Context, name, provider string) (io.ReadCloser, error) {
	p := m.provider(provider)
	if p == nil {
		return nil, requestErrorf("unknown backup provider %q", provider)
	}
	if err := safeBackupFilename(name); err != nil {
		return nil, requestErrorf("%v", err)
	}
	rc, err := p.Download(ctx, name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return nil, err
	}
	// The local provider hands back the file itself: anything but a regular
	// file (a directory created by hand in the backup dir) would fail only
	// after the 200 and the attachment headers have gone out.
	if f, ok := rc.(*os.File); ok {
		if fi, statErr := f.Stat(); statErr != nil || !fi.Mode().IsRegular() {
			f.Close()
			return nil, fmt.Errorf("%w: %s is not a backup archive", ErrNotFound, name)
		}
	}
	return rc, nil
}

// DeleteBackup deletes a backup by name from the specified provider.
func (m *BackupManager) DeleteBackup(name, provider string) error {
	p := m.provider(provider)
	if p == nil {
		return requestErrorf("unknown backup provider %q", provider)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := p.Delete(ctx, name); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return err
	}
	return nil
}

// ScheduleBackup starts the automatic periodic backup goroutine. It can be
// called multiple times; only one goroutine runs at a time.
func (m *BackupManager) ScheduleBackup(interval time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.cancel != nil {
		m.cancel()
	}
	m.schedule = interval
	if interval <= 0 {
		m.running = false
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.running = true
	m.cronExpr = ""
	started := time.Now()
	m.nextRun = started.Add(interval)
	setNext := func(at time.Time) {
		m.mu.Lock()
		if ctx.Err() == nil { // else another schedule owns nextRun
			m.nextRun = at
		}
		m.mu.Unlock()
	}

	go func() {
		// Counted from the newest backup, not from the start of UWAS: a long
		// interval never ended on a server restarted within it (F73315).
		next := started.Add(interval)
		if last := m.newestFullBackup(ctx); !last.IsZero() && last.Before(started) {
			next = last.Add(interval)
			if soonest := started.Add(min(interval, overdueBackupDelay)); next.Before(soonest) {
				next = soonest
			}
			setNext(next)
		}
		timer := time.NewTimer(time.Until(next))
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				if ctx.Err() != nil {
					return // cancelled while the last backup ran (F73848)
				}
				next = time.Now().Add(interval)
				setNext(next)
				info, err := m.CreateBackup(m.defaultProvider())
				if err != nil {
					m.logger.Error("scheduled backup failed", "error", err)
				}
				m.mu.Lock()
				cb := m.onBackup
				m.mu.Unlock()
				if cb != nil {
					cb(info, err)
				}
				timer.Reset(time.Until(next))
			case <-ctx.Done():
				return
			}
		}
	}()
}

// overdueBackupDelay is how long after its start an interval schedule waits with
// a backup that is already due, so that it does not run while UWAS starts.
const overdueBackupDelay = 5 * time.Minute

// newestFullBackup returns when the newest full backup at the default provider
// was made, or the zero time when there is none or it cannot be told.
func (m *BackupManager) newestFullBackup(ctx context.Context) time.Time {
	var newest time.Time
	p := m.provider(m.defaultProvider())
	if p == nil {
		return newest
	}
	ctx, cancel := context.WithTimeout(ctx, listBackupsTimeout)
	defer cancel()
	items, err := p.List(ctx)
	if err != nil {
		if ctx.Err() != context.Canceled {
			m.logger.Warn("backup schedule: the newest backup is not known, waiting a full interval", "provider", p.Name(), "error", err)
		}
		return newest
	}
	for _, it := range items {
		if strings.HasPrefix(it.Name, "uwas-backup-") && it.Created.After(newest) {
			newest = it.Created
		}
	}
	return newest
}

// ScheduleStatus returns the current schedule interval and whether it is active.
func (m *BackupManager) ScheduleStatus() (interval time.Duration, active bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.schedule, m.running
}

// ScheduleBackupCron starts the automatic backup goroutine using a cron expression.
// The expression is a 5-field cron: "minute hour day month weekday"
// Example: "0 2 * * *" = daily at 2:00 AM
// Supports: * (any), numbers, ranges (1-5), steps (*/5), lists (1,3,5)
func (m *BackupManager) ScheduleBackupCron(cronExpr string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.cancel != nil {
		m.cancel()
	}
	m.cronExpr = cronExpr
	// The cron replaces the interval ticker; a stale m.schedule would keep
	// ScheduleStatus/ScheduleDetail reporting (and next_backup deriving from)
	// an interval that no longer runs.
	m.schedule = 0
	if cronExpr == "" {
		m.running = false
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.running = true

	go func() {
		timer := time.NewTimer(0) // allocated once; reset each iteration
		defer timer.Stop()
		for {
			next := nextCronRun(cronExpr)
			if next.IsZero() {
				// Invalid/impossible expression: the schedule will never fire, so
				// don't leave the manager reporting itself as actively running.
				m.mu.Lock()
				m.running = false
				m.mu.Unlock()
				return
			}
			wait := time.Until(next)
			if wait <= 0 {
				wait = time.Minute // safety: if we're already past, wait 1 min
			}
			if !timer.Stop() {
				// Drain a fired-but-unreceived value if there is one. On the
				// iteration after a fire, the select below has already
				// consumed the value, so a plain <-timer.C here would block
				// forever and wedge the schedule after its first run.
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(wait)

			select {
			case <-timer.C:
				if ctx.Err() != nil {
					return
				}
				info, err := m.CreateBackup(m.defaultProvider())
				if err != nil {
					m.logger.Error("scheduled backup failed", "error", err)
				}
				m.mu.Lock()
				cb := m.onBackup
				m.mu.Unlock()
				if cb != nil {
					cb(info, err)
				}
			case <-ctx.Done():
				return
			}
		}
	}()
}

// ValidCronExpression reports whether expr is a five-field cron expression that
// fires within the next two years, which is what ApplySchedule accepts.
func ValidCronExpression(expr string) bool { return !nextCronRun(expr).IsZero() }

// nextCronRun returns the next time a cron expression should fire.
// Returns zero time if the expression is invalid.
func nextCronRun(expr string) time.Time {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return time.Time{}
	}
	// parseInt skips every non-digit, so a token such as "mon" or "abc" would
	// silently read as 0 (Sunday / minute 0) instead of being refused.
	for _, f := range fields {
		if strings.Trim(f, "0123456789*,-/") != "" {
			return time.Time{}
		}
	}
	// minute hour day month weekday
	minuteField, hourField, dayField, monthField, weekdayField := fields[0], fields[1], fields[2], fields[3], fields[4]
	// Vixie/Cronie retain the star flag for a leading "*/n" too.
	domRestricted := !strings.HasPrefix(dayField, "*")
	dowRestricted := !strings.HasPrefix(weekdayField, "*")
	dayField, monthField = cronStepsFromOne(dayField), cronStepsFromOne(monthField)

	loc := time.Local
	now := time.Now().In(loc)

	// Walk real calendar days with AddDate so month lengths, day 31, and leap
	// years are handled correctly. The previous hand-rolled index math built
	// candidates as 1+(i%30), so day 31 never occurred (day-31 schedules never
	// fired) and February slots normalized forward into March; it also derived
	// the candidate year (i/360) inconsistently from the returned year (i/365).
	startDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	for d := 0; d < 366*2; d++ {
		candidate := startDay.AddDate(0, 0, d)

		// Check month
		if !matchCronField(int(candidate.Month()), monthField) {
			continue
		}
		// Check day of month and weekday. When BOTH fields are restricted,
		// POSIX/Vixie crontab ORs them ("the command will be run when either
		// field matches", man 5 crontab); UWAS ANDed them, so
		// "0 0 13 * 5" (the 13th OR every Friday) fired only on a Friday
		// that was also the 13th — a schedule that almost never ran. A leading
		// "*" (including a leading step expression) keeps the star flag and ANDs.
		domMatch := matchCronField(candidate.Day(), dayField)
		dowMatch := matchCronField(int(candidate.Weekday())%7, normalizeCronWeekdayField(weekdayField))
		if domRestricted && dowRestricted {
			if !domMatch && !dowMatch {
				continue
			}
		} else if !domMatch || !dowMatch {
			continue
		}

		// Find matching hour
		for h := 0; h < 24; h++ {
			if !matchCronField(h, hourField) {
				continue
			}
			// Find matching minute
			for min := 0; min < 60; min++ {
				if !matchCronField(min, minuteField) {
					continue
				}
				next := time.Date(candidate.Year(), candidate.Month(), candidate.Day(), h, min, 0, 0, loc)
				if next.After(now) {
					return next
				}
			}
		}
	}
	return time.Time{}
}

// cronStepsFromOne writes the "*/n" terms of a day or month field as "1/n".
// cron counts steps from the first value of a field, and these begin at 1:
// "*/2" is the days 1, 3, 5…, "*/3" the months January, April… (F73856).
func cronStepsFromOne(field string) string {
	terms := strings.Split(field, ",")
	for i, term := range terms {
		if step, ok := strings.CutPrefix(term, "*/"); ok {
			terms[i] = "1/" + step
		}
	}
	return strings.Join(terms, ",")
}

// matchCronField checks if a value matches a cron field pattern.
func matchCronField(value int, field string) bool {
	if field == "*" {
		return true
	}
	// A list may mix ranges and single values ("1-5,30"), so it has to be
	// split before any single-term form is tried. The range test used to come
	// first, so "1-5,30" went to it, split on "-" into ["1", "5,30"], and
	// parseInt silently dropped the comma: the field became the range 1-530 and
	// matched every minute instead of {1,2,3,4,5,30}. An operator asking for a
	// few nightly backup windows got all of them.
	if strings.Contains(field, ",") {
		for _, term := range strings.Split(field, ",") {
			if matchCronTerm(value, term) {
				return true
			}
		}
		return false
	}
	return matchCronTerm(value, field)
}

// matchCronTerm matches a single comma-free cron term: "*", "*/5", "1-5",
// "59-0", or a bare value with the weekday 7 → 0 alias.
func matchCronTerm(value int, term string) bool {
	if term == "*" {
		return true
	}
	// Handle step values: */5
	if strings.HasPrefix(term, "*/") {
		step := parseInt(strings.TrimPrefix(term, "*/"))
		return step > 0 && value%step == 0
	}
	// Handle a step on a range or start: "0-30/10" (0,10,20,30) and "5/15"
	// (5,20,35,...). parseInt skips non-digits, so without this the '/' was
	// dropped and "0-30/10" matched 0-3010 — every minute (F1960).
	if base, stepText, ok := strings.Cut(term, "/"); ok {
		step := parseInt(stepText)
		if step <= 0 {
			return false
		}
		low, high := parseInt(base), int(^uint(0)>>1)
		if l, h, isRange := strings.Cut(base, "-"); isRange {
			low, high = parseInt(l), parseInt(h)
		}
		return low <= high && value >= low && value <= high && (value-low)%step == 0
	}
	// Handle ranges: 1-5 or wrapped ranges: 59-0 (minute 59 through 0)
	if strings.Contains(term, "-") {
		if parts := strings.Split(term, "-"); len(parts) == 2 {
			low := parseInt(parts[0])
			high := parseInt(parts[1])
			if low <= high {
				return value >= low && value <= high
			}
			// Wrapped range (low > high): e.g. "59-0" means 59→0→59.
			return value >= low || value <= high
		}
	}
	// Handle single value. The weekday 7≡Sunday alias is folded into the
	// weekday field by normalizeCronWeekdayField at the nextCronRun call
	// site — applying it here leaked into the minute/hour/day/month fields,
	// where term "7" then also matched value 0 (e.g. "0 7 * * *" fired at
	// midnight as well as 07:00).
	return parseInt(term) == value
}

// normalizeCronWeekdayField folds cron's weekday 7 (Sunday alias) onto 0 in
// every term of the WEEKDAY field so range matching sees Sunday. Applied only
// to the weekday field: in the minute/hour/day/month fields 7 is just 7.
// Vixie cron folds dow 7 into 0 after range expansion, so "1-7" (Mon-Sun) and
// "5-7" (Fri-Sun) include Sunday, and "7-7" means Sunday rather than a value
// no weekday candidate (0..6) can ever hold — without the fold, "7-7" matched
// nothing and the whole schedule never fired. "1-7" normalizes to "1-0",
// which the existing wrapped-range branch matches as {1..6, 0}.
func normalizeCronWeekdayField(field string) string {
	if field == "*" || field == "" {
		return field
	}
	terms := strings.Split(field, ",")
	for i, term := range terms {
		terms[i] = normalizeCronWeekdayTerm(term)
	}
	return strings.Join(terms, ",")
}

func normalizeCronWeekdayTerm(term string) string {
	base, step := term, ""
	if idx := strings.Index(term, "/"); idx != -1 {
		base, step = term[:idx], term[idx:]
	}
	// Expand stepped terms before folding Sunday: 1-7/2 selects 1,3,5,7,
	// whereas folding the endpoint first creates the empty range 1-0/2.
	if step != "" && base != "*" {
		var days []string
		for day := 0; day <= 7; day++ {
			if matchCronTerm(day, term) {
				days = append(days, fmt.Sprint(day%7))
			}
		}
		if len(days) > 0 {
			return strings.Join(days, ",")
		}
		return term
	}
	if parts := strings.Split(base, "-"); len(parts) == 2 {
		base = foldCronWeekday7(parts[0]) + "-" + foldCronWeekday7(parts[1])
	} else {
		base = foldCronWeekday7(base)
	}
	return base + step
}

// foldCronWeekday7 maps a single cron weekday token "7" to "0" (both Sunday).
func foldCronWeekday7(token string) string {
	if strings.TrimSpace(token) == "7" {
		return "0"
	}
	return token
}

func parseInt(s string) int {
	n := 0
	for _, c := range s {
		if c >= '0' && c <= '9' {
			n = n*10 + int(c-'0')
		}
	}
	return n
}

// SetKeepCount updates the number of backups to retain.
func (m *BackupManager) SetKeepCount(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n > 0 {
		m.keepCount = n
	}
}

// Stop stops any running scheduled backup.
func (m *BackupManager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.running = false
}

// pruneOld removes the oldest backups from the provider, keeping at most
// m.keepCount entries.
func (m *BackupManager) pruneOld(provider string) {
	p := m.provider(provider)
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	items, err := p.List(ctx)
	if err != nil {
		m.logger.Warn("pruneOld: provider list failed, retention policy skipped", "provider", provider, "error", err)
		return
	}
	// Only prune full backups. The local provider's List returns every *.tar.gz,
	// so without this filter full-backup retention would delete per-domain
	// backups (uwas-domain-*), which have their own lifecycle.
	var fulls []BackupInfo
	for _, it := range items {
		if strings.HasPrefix(it.Name, "uwas-backup-") {
			fulls = append(fulls, it)
		}
	}
	// Snapshot the retention count under the lock SetKeepCount writes it with.
	// pruneOld runs on the backup goroutine — CreateBackup releases m.mu before
	// calling it (backup.go:274-279) — while the admin API updates keep from an
	// HTTP goroutine, so reading m.keepCount here without the lock was a data
	// race. Taking one snapshot also removes the crash the race enabled: the
	// length check and the slice used to be two separate reads, so keepCount
	// could grow past len(fulls) between them and panic on fulls[keepCount:].
	m.mu.Lock()
	keepCount := m.keepCount
	m.mu.Unlock()

	if len(fulls) <= keepCount {
		return
	}
	// Sort newest first, then delete everything past keepCount.
	sort.Slice(fulls, func(i, j int) bool {
		if !fulls[i].Created.Equal(fulls[j].Created) {
			return fulls[i].Created.After(fulls[j].Created)
		}
		// Equal times — e.g. the SFTP ls fallback, which reports no mtime and
		// leaves every Created zero. The name embeds the UTC creation
		// timestamp, so the larger name is the newer backup.
		return fulls[i].Name > fulls[j].Name
	})
	for _, item := range fulls[keepCount:] {
		if err := p.Delete(ctx, item.Name); err != nil {
			m.logger.Warn("prune backup failed", "name", item.Name, "error", err)
		} else {
			m.logger.Info("pruned old backup", "name", item.Name, "provider", provider)
		}
	}
}

// --- tar helpers ---

func addFileToTar(tw *tar.Writer, srcPath, archiveName string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	return writeTarFile(tw, f, info, archiveName)
}

// writeTarFile writes one regular file, already opened and stat'ed, to tw.
func writeTarFile(tw *tar.Writer, f *os.File, info fs.FileInfo, archiveName string) error {
	hdr := &tar.Header{
		Name:    archiveName,
		Size:    info.Size(),
		Mode:    int64(info.Mode()),
		ModTime: info.ModTime(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	// Copy exactly the size the header declares. A live file (a log in a web
	// root) can grow or shrink between Stat and the read; an unbounded copy
	// then failed with ErrWriteTooLong (aborting the directory walk) or left
	// the entry short, breaking every later WriteHeader. Extra bytes are left
	// out and a shortfall is zero-padded, so the stream stays valid.
	n, err := io.CopyN(tw, f, hdr.Size)
	if err == io.EOF {
		var zeros [32 << 10]byte
		for rem := hdr.Size - n; rem > 0; {
			k := min(rem, int64(len(zeros)))
			if _, err := tw.Write(zeros[:k]); err != nil {
				return err
			}
			rem -= k
		}
		return nil
	}
	return err
}

// importDatabaseDumpFunc is the function used to import database dumps.
// It can be overridden in tests.
var importDatabaseDumpFunc = importDatabaseDumpReal

// mysqlConnectArgs builds the argument list for the mysql CLI based on
// optional UWAS_DB_HOST / UWAS_DB_PORT environment variables. When unset
// (the default in production), mysql uses its built-in Unix socket path —
// preserving existing behavior. When set (e.g. in CI with a TCP service
// container), mysql connects via TCP.
func mysqlConnectArgs() []string {
	var args []string
	if host := os.Getenv("UWAS_DB_HOST"); host != "" {
		args = append(args, "--host="+host)
	}
	if port := os.Getenv("UWAS_DB_PORT"); port != "" {
		args = append(args, "--port="+port)
	}
	if user := os.Getenv("UWAS_DB_USER"); user != "" {
		args = append(args, "--user="+user)
	}
	return args
}

// mysqlConnectEnv returns the environment for the mysql client. The password
// travels as MYSQL_PWD rather than --password=: argv is readable by every
// local user through /proc/<pid>/cmdline, the environment only by the owner.
func mysqlConnectEnv() []string {
	if pass := os.Getenv("UWAS_DB_PASSWORD"); pass != "" {
		return append(os.Environ(), "MYSQL_PWD="+pass)
	}
	return nil
}

// lookClient finds a MySQL/MariaDB client tool. The mysql-named binary is
// preferred so existing hosts behave as before; MariaDB 11 hosts that ship only
// the mariadb-named one are found second (F39601), as the database manager does.
func lookClient(mysqlName, mariadbName string) (string, error) {
	if bin, err := exec.LookPath(mysqlName); err == nil {
		return bin, nil
	}
	if bin, err := exec.LookPath(mariadbName); err == nil {
		return bin, nil
	}
	return "", exec.ErrNotFound
}

// errNoImportClient: the dump was not imported because this host has no client.
var errNoImportClient = errors.New("no mysql or mariadb client")

func importDatabaseDumpReal(data io.Reader, log *logger.Logger) error {
	mysqlBin, err := lookClient("mysql", "mariadb")
	if err != nil {
		// Non-fatal: allow a files-only restore on a host without mysql.
		log.Warn("backup restore: mysql not found, skipping DB import")
		return errNoImportClient
	}
	// --binary-mode: a dump line "\! cmd" or "system cmd" would otherwise run
	// cmd as root, so a tampered archive in remote storage became a shell.
	cmd := exec.Command(mysqlBin, append([]string{"--binary-mode"}, mysqlConnectArgs()...)...)
	cmd.Env = mysqlConnectEnv()
	cmd.Stdin = data // never held in memory: a dump can be gigabytes (F2410, F73552)
	out, err := cmd.CombinedOutput()
	if err != nil {
		log.Error("backup restore: mysql import failed", "error", err, "output", string(out))
		if reason := strings.TrimSpace(string(out)); reason != "" {
			return fmt.Errorf("mysql import failed: %w: %s", err, reason) // F73243
		}
		return fmt.Errorf("mysql import failed: %w", err)
	}
	log.Info("backup restore: database imported")
	return nil
}

// CreateDomainBackup creates a backup of a single domain (web root + domain config + DB).
func (m *BackupManager) CreateDomainBackup(domain, webRoot, dbName, provider string) (*BackupInfo, error) {
	return m.CreateDomainBackupFrom(domain, webRoot, "", dbName, provider)
}

// CreateDomainBackupFrom is CreateDomainBackup for a site whose database is in
// the UWAS database container of that name; "" is this machine's server
// (F73550).
func (m *BackupManager) CreateDomainBackupFrom(domain, webRoot, container, dbName, provider string) (*BackupInfo, error) {
	p := m.provider(provider)
	if p == nil {
		return nil, requestErrorf("unknown backup provider %q", provider)
	}
	if dbName != "" && !database.ValidDBIdentifier(dbName) {
		return nil, fmt.Errorf("invalid database name %q", dbName)
	}

	// Nanosecond precision, like Create: a second-resolution name let two
	// backups in the same second replace each other (F3500).
	ts := time.Now().UTC().Format("20060102-150405.000000000")
	filename := fmt.Sprintf("uwas-domain-%s-%s.tar.gz", backupNameLabel(domain), ts)

	m.mu.Lock()
	domainsDir := m.domainsDir
	configPath := m.configPath
	m.mu.Unlock()

	ctx := context.Background() // bounded by progress inside archiveAndUpload (F9810)
	var notes []string          // what the backup does not hold (F73462)

	spoolDir := m.stagingDir()
	size, err := archiveAndUpload(ctx, p, spoolDir, filename, func(tw *tar.Writer) error {
		if webRoot != "" {
			if info, statErr := os.Stat(webRoot); statErr == nil && info.IsDir() {
				if err := addDirToTarWith(tw, webRoot, "site", m.logger, noteLeftOut(&notes, webRoot)); err != nil {
					return fmt.Errorf("archive web root: %w", err)
				}
			} else if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
				// Unreadable is not absent, as in CreateBackup (F72926).
				return fmt.Errorf("archive web root: %w", statErr)
			}
		}
		hasConfig := false
		if domainsDir != "" {
			cfgFile := filepath.Join(domainsDir, domain+".yaml")
			if _, statErr := os.Stat(cfgFile); statErr == nil {
				if err := addFileToTar(tw, cfgFile, "config/"+domain+".yaml"); err != nil {
					return fmt.Errorf("archive domain config: %w", err)
				}
				hasConfig = true
			} else if !errors.Is(statErr, fs.ErrNotExist) {
				return fmt.Errorf("archive domain config: %w", statErr) // F72926
			}
		}
		// The site may be defined under another file name, in an include file
		// or in the main config (F73107).
		if !hasConfig {
			if data := m.siteConfig(configPath, domainsDir, domain); data == nil {
				m.logger.Warn("backup: no config found for the domain, the backup does not hold it", "domain", domain)
				notes = append(notes, "no configuration was found for "+domain)
			} else if err := addBytesToTar(tw, data, "config/"+domain+".yaml"); err != nil {
				return fmt.Errorf("archive domain config: %w", err)
			}
		}
		if dbName != "" {
			dump, err := newSpool(spoolDir)
			if err != nil {
				return fmt.Errorf("database dump for %s: %w", dbName, err)
			}
			defer dump.discard()
			if dumpErr := m.acceptReducedDump(dumpSiteDatabase(container, dbName, dump.File), &notes); dumpErr != nil {
				// Surface the failure: a DB-less archive would be presented
				// as a complete backup (same no-silent-drop rule as
				// RestoreBackup's skipped entries).
				return fmt.Errorf("database dump for %s: %w", dbName, dumpErr)
			}
			if err := dump.addToTar(tw, "database/"+dbName+".sql"); err != nil {
				return fmt.Errorf("write database dump to tar: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	m.logger.Info("domain backup created", "domain", domain, "name", filename, "size", size)
	return &BackupInfo{Name: filename, Size: size, Created: time.Now().UTC(), Provider: provider, Warnings: notes}, nil
}

// backupNameLabel makes a host usable inside an archive name. Remote providers
// only accept [A-Za-z0-9._-] (safeBackupFilename), but a configured host may be
// a wildcard ("*.example.com") or carry a port; every other byte becomes "_".
func backupNameLabel(host string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, host)
}

// dumpDatabaseFunc is the function used to dump a single database.
// It can be overridden in tests.
var dumpDatabaseFunc = dumpDatabaseReal

// dumpSiteDatabase writes the dump of a site's database to out: from this
// machine's server, or from the UWAS database container named.
func dumpSiteDatabase(container, dbName string, out *os.File) error {
	if container == "" {
		return dumpDatabaseFunc(dbName, out)
	}
	return database.DockerDBExportTo(container, dbName, out)
}

func dumpDatabaseReal(dbName string, out *os.File) error {
	if !database.ValidDBIdentifier(dbName) {
		return fmt.Errorf("invalid database name %q", dbName)
	}
	mysqldump, err := lookClient("mysqldump", "mariadb-dump")
	if err != nil {
		return err
	}
	// The same UWAS_DB_* settings the restore honours: without them a remote or
	// containerized database is never dumped (F39600).
	// Routines and events are left out of a dump unless asked for (F72921).
	args := append(mysqlConnectArgs(), "--single-transaction", "--quick")
	return runDump(out, mysqldump, args, []string{"--routines", "--events"}, "stored routines, events", dbName)
}

// reducedDumpError comes with a usable dump that lacks what missing names.
type reducedDumpError struct {
	missing string
	cause   error // why the complete dump failed
}

func (e *reducedDumpError) Error() string {
	msg := fmt.Sprintf("dump lacks %s: %v", e.missing, e.cause)
	var ee *exec.ExitError
	if errors.As(e.cause, &ee) && len(ee.Stderr) > 0 {
		msg += ": " + strings.TrimSpace(string(ee.Stderr))
	}
	return msg
}

func (e *reducedDumpError) Unwrap() error { return e.cause }

// runDump runs the dump client with the extra options. An account without the
// rights they need fails the whole dump, so a failure is retried once without
// them: a database without its routines beats a backup without the database
// (F72921). The dump then comes with a *reducedDumpError. If the retry fails
// too, the first error is returned. Each attempt has its own output.
func runDump(out *os.File, bin string, args, extra []string, missing string, tail ...string) error {
	run := func(opts ...[]string) error {
		// Each attempt starts over.
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := out.Truncate(0); err != nil {
			return err
		}
		cmd := exec.Command(bin, slices.Concat(opts...)...)
		cmd.Env = mysqlConnectEnv() // F39600
		cmd.Stdout = out            // not through memory: a database can outgrow it (F73552)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			ee.Stderr = stderr.Bytes()
		}
		return err
	}
	// The client's own message is the reason; the exit status is not (F73243).
	withReason := func(err error) error {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return err
	}
	err := run(args, extra, tail)
	if err == nil {
		return nil
	}
	if retryErr := run(args, tail); retryErr != nil {
		return withReason(err)
	}
	return &reducedDumpError{missing: missing, cause: err}
}

// acceptReducedDump logs and notes what a reduced dump lacks and clears its
// error; every other error is returned as it is.
func (m *BackupManager) acceptReducedDump(err error, notes *[]string) error {
	var reduced *reducedDumpError
	if !errors.As(err, &reduced) {
		return err
	}
	m.logger.Warn("backup: the database dump is incomplete, the dump account may lack the rights for the rest",
		"missing", reduced.missing, "error", err)
	*notes = append(*notes, "the database "+reduced.Error())
	return nil
}

// addDockerDump archives one container's dump. A dump that fails is reported
// through incomplete; only a failed write to the archive is an error.
func (m *BackupManager) addDockerDump(tw *tar.Writer, dir, name string, dump DockerDump, incomplete func(string, error)) error {
	out, err := newSpool(dir)
	if err == nil {
		defer out.discard()
		err = dump(out.File)
	}
	if err != nil {
		m.logger.Warn("backup: docker dump failed", "container", name, "error", err)
		incomplete("not all Docker databases are included", fmt.Errorf("%s: %w", name, err))
		return nil
	}
	if err := out.addToTar(tw, "databases/docker-"+name+".sql"); err != nil {
		return fmt.Errorf("write docker DB dump to tar: %w", err)
	}
	m.logger.Info("backup: docker DB dumped", "container", name)
	return nil
}

// dumpAllDatabasesFunc is the function used to dump all databases.
// It can be overridden in tests.
var dumpAllDatabasesFunc = dumpAllDatabasesReal

// dockerDumpFn dumps all Docker container databases. Set by server.go at init.
// It returns one dump per container name, to be written one at a time, and a
// non-nil error when a container could not be listed or is not running (the map
// then holds the others).
var dockerDumpFn func() (map[string]DockerDump, error)

// DockerDump writes the SQL dump of one container's databases to w. It is not
// held in memory: a database can outgrow it (F73612).
type DockerDump func(w io.Writer) error

// SetDockerDumpFunc sets the function that dumps Docker container databases.
func SetDockerDumpFunc(fn func() (map[string]DockerDump, error)) {
	dockerDumpFn = fn
}

func dumpAllDatabasesReal(out *os.File) error {
	mysqldump, err := lookClient("mysqldump", "mariadb-dump")
	if err != nil {
		return err
	}
	// Routines and events as in dumpDatabaseReal. The dump holds the grant
	// tables, which the server it is restored to reads again only after FLUSH
	// PRIVILEGES: until then the sites' accounts do not exist there (F72922).
	args := append(mysqlConnectArgs(), "--all-databases", "--single-transaction", "--quick", "--lock-tables=false")
	return runDump(out, mysqldump, args, []string{"--routines", "--events", "--flush-privileges"},
		"stored routines, events, FLUSH PRIVILEGES")
}

// Sparse files cost a backup their apparent size: the tar entry must carry
// every byte, so a tenant who truncates a file to 16 TiB makes the archive read
// and compress 16 TiB of zeros (F14900). A file that is mostly hole is archived
// only while the walk's total of such files stays within the budget below; real,
// fully allocated files are never limited.
var (
	sparseMinApparent    = int64(1) << 30  // smaller sparse files are harmless
	sparseApparentBudget = int64(16) << 30 // apparent bytes of mostly-hole files per walk
)

const sparseRatio = 16 // "mostly hole": allocated*sparseRatio < apparent

func addDirToTar(tw *tar.Writer, srcDir, archivePrefix string) error {
	return addDirToTarWith(tw, srcDir, archivePrefix, nil, nil)
}

// leftOut collects what a walk of one root did not archive: mostly empty files
// by path, links as one note.
type leftOut struct {
	notes *[]string
	root  string
	files int
	links []string // the first few
	nLink int
}

func noteLeftOut(notes *[]string, root string) *leftOut { return &leftOut{notes: notes, root: root} }

func (l *leftOut) sparse(rel string) {
	if l.files++; l.files == maxSkippedNamed {
		rel = "and more (see the log)"
	} else if l.files > maxSkippedNamed {
		return
	}
	*l.notes = append(*l.notes, "mostly empty file left out of "+l.root+": "+rel)
}

// link records a symbolic link. A restored site lacks them, and nothing said so
// (F73557). node_modules holds a link per command, which npm makes again.
func (l *leftOut) link(rel, target string) {
	if slices.Contains(strings.Split(filepath.ToSlash(rel), "/"), "node_modules") {
		return
	}
	if l.nLink++; l.nLink <= maxNamedLinks {
		l.links = append(l.links, rel+" -> "+target)
	}
}

func (l *leftOut) done() {
	if l.nLink == 0 {
		return
	}
	names := strings.Join(l.links, ", ")
	if more := l.nLink - len(l.links); more > 0 {
		names += fmt.Sprintf(" and %d more", more)
	}
	*l.notes = append(*l.notes, "links are not backed up, recreate them after a restore of "+l.root+": "+names)
}

// maxNamedLinks bounds the links a backup names per root.
const maxNamedLinks = 5

// addDirToTarWith is addDirToTar reporting skipped sparse files to log and
// their paths below srcDir, with the links it meets, to skipped.
func addDirToTarWith(tw *tar.Writer, srcDir, archivePrefix string, log *logger.Logger, skipped *leftOut) error {
	if skipped != nil {
		defer skipped.done()
	}
	sparseBudget := sparseApparentBudget
	// WalkDir visits a symlinked root as a lone symlink entry, which the
	// skip below would drop: a root on a second volume (linked into place)
	// was archived empty and reported as a good backup. Resolve the root
	// itself; links found inside it are still skipped.
	if real, err := filepath.EvalSymlinks(srcDir); err == nil {
		srcDir = real
	}
	// Files are opened through this handle so a tenant swapping an entry for
	// a symlink after the walk listed it cannot redirect root outside the tree.
	// A root that cannot be opened (dangling link, missing) is left to the
	// walk, which skips a link and reports a missing path as it always did.
	root, rootErr := os.OpenRoot(srcDir)
	if rootErr == nil {
		defer func() { _ = root.Close() }()
	}
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// An entry deleted while the walk was running is skipped; the
			// root itself missing is still reported.
			if errors.Is(err, fs.ErrNotExist) && path != srcDir {
				return nil
			}
			return err
		}

		// Skip symlinks (files and directories) to prevent archiving outside the web root.
		if d.Type()&fs.ModeSymlink != 0 {
			if skipped != nil {
				if rel, err := filepath.Rel(srcDir, path); err == nil {
					target, _ := os.Readlink(path)
					skipped.link(rel, target)
				}
			}
			return nil
		}

		// Skip every other non-regular entry. addFileToTar opens the path, and
		// os.Open on a FIFO with no writer blocks forever, so one named pipe in a
		// customer's web root would hang the whole scheduled backup permanently.
		// A socket or device instead fails with ENXIO, and the propagated error
		// aborted the whole walk, silently dropping every file after it. This
		// mirrors the restore side, which only accepts tar.TypeReg entries.
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}

		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		archiveName := filepath.ToSlash(filepath.Join(archivePrefix, rel))

		if d.IsDir() {
			hdr := &tar.Header{
				Name:     archiveName + "/",
				Typeflag: tar.TypeDir,
				Mode:     int64(info.Mode()),
				ModTime:  info.ModTime(),
			}
			return tw.WriteHeader(hdr)
		}

		if alloc, ok := allocatedBytes(info); ok && info.Size() >= sparseMinApparent && alloc*sparseRatio < info.Size() {
			if info.Size() > sparseBudget {
				if log != nil {
					log.Warn("backup: skipped a mostly-hole sparse file over the sparse budget",
						"path", path, "apparent_bytes", info.Size(), "allocated_bytes", alloc)
				}
				if skipped != nil {
					skipped.sparse(rel)
				}
				return nil
			}
			sparseBudget -= info.Size()
		}

		if root == nil {
			return rootErr
		}
		return addRootFileToTar(tw, root, rel, archiveName, log)
	})
}

// IsInsideDir checks that resolved path is inside the base directory (zip-slip guard).
func IsInsideDir(path, base string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	return strings.HasPrefix(abs, baseAbs+string(filepath.Separator)) || abs == baseAbs
}

// siteArchiveDir names a domain root inside the archive's sites/ tree.
// RestoreBackup writes sites/<rel> back under web_root, so a root inside
// web_root is stored by its path relative to web_root and round-trips to the
// same place. Any other root is stored by its absolute path below
// externalSites, so that no two sites share a name (F73106).
func siteArchiveDir(webRoot, root string) string {
	if webRoot != "" {
		if rel, err := filepath.Rel(filepath.Clean(webRoot), filepath.Clean(root)); err == nil &&
			rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	return externalSites + strings.TrimPrefix(strings.ReplaceAll(filepath.ToSlash(root), ":", ""), "/")
}

// externalSites holds the roots outside web_root inside the sites/ tree.
const externalSites = "_external/"

// externalSiteRoot returns the configured domain root the archive path rel
// (below sites/) belongs to and the path inside it, "" when none is. Only
// configured roots count: an archive must not name its own destination.
func externalSiteRoot(webRoot string, roots []string, rel string) (root, sub string) {
	best := ""
	for _, r := range roots {
		if r == "" {
			continue
		}
		dir := strings.TrimSuffix(siteArchiveDir(webRoot, r), "/") + "/"
		if strings.HasPrefix(dir, externalSites) && strings.HasPrefix(rel, dir) && len(dir) > len(best) {
			best, root, sub = dir, r, strings.TrimPrefix(rel, dir)
		}
	}
	return root, sub
}

// safeRestorePath joins an archive-relative path to a restore root while
// rejecting traversal and existing symlink escapes.
func safeRestorePath(base, rel string) (string, bool) {
	if base == "" || rel == "" || filepath.IsAbs(rel) {
		return "", false
	}
	rel = filepath.Clean(filepath.FromSlash(rel))
	if rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
		return "", false
	}

	target := filepath.Join(base, rel)
	if !IsInsideDir(target, base) {
		return "", false
	}

	// The target must not already be a symlink: writing through it would land
	// wherever it points, not inside the restore root.
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", false
	}

	// Compare base and target with every symlink resolved on BOTH sides.
	// Resolving only one of them rejected any restore root reached through a
	// symlink — a web root on a second volume, or simply a destination
	// directory that does not exist yet, where EvalSymlinks(base) failed and
	// left the base unresolved while the target's existing ancestor came back
	// resolved. RestoreBackup answers a rejected path with `continue`, so
	// those entries were dropped and the restore still reported success.
	baseReal, err := resolveExistingPrefix(base)
	if err != nil {
		return "", false
	}
	targetReal, err := resolveExistingPrefix(target)
	if err != nil {
		return "", false
	}
	if !IsInsideDir(targetReal, baseReal) {
		return "", false
	}

	return target, true
}

// resolveExistingPrefix resolves the symlinks in the part of path that exists
// and appends the components that do not exist yet unchanged, so a directory
// the restore has not created can still be compared against its eventual
// location. It is the containment check's notion of "where this really is".
func resolveExistingPrefix(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}

	existing := abs
	var missing []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", fmt.Errorf("no existing ancestor for %s", path)
		}
		missing = append([]string{filepath.Base(existing)}, missing...)
		existing = parent
	}

	real, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{real}, missing...)...), nil
}

// ScheduleDetail returns the current backup schedule details for the admin UI.
type ScheduleDetail struct {
	Enabled    bool   `json:"enabled"`
	Interval   string `json:"interval"`
	Keep       int    `json:"keep"`
	LastBackup string `json:"last_backup,omitempty"`
	NextBackup string `json:"next_backup,omitempty"`
	Provider   string `json:"provider"`
	// Cron is the five-field expression when the schedule is cron-based
	// (backup.cron); Interval is empty then.
	Cron string `json:"cron,omitempty"`
}

func (m *BackupManager) ScheduleDetail() ScheduleDetail {
	m.mu.Lock()
	defer m.mu.Unlock()

	provider := m.cfg.Provider
	if provider == "" {
		provider = "local"
	}

	simplifyInterval := func(d time.Duration) string {
		// Days only for whole days: the dashboard re-submits this value, and
		// "1d" for 36h turned the schedule into 24h on the next save (F69600).
		if d > 0 && d%(24*time.Hour) == 0 {
			return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
		}
		if d%time.Hour == 0 {
			return fmt.Sprintf("%dh", int(d/time.Hour))
		}
		return d.String()
	}

	// A cron schedule (backup.cron) left both times and the interval blank:
	// next was derived only from an interval, and last only once this process
	// had run a backup (#163).
	var lastBak, nextBak string
	if !m.lastBackup.IsZero() {
		lastBak = m.lastBackup.UTC().Format(time.RFC3339)
	}
	switch {
	case m.running && m.cronExpr != "":
		if next := nextCronRun(m.cronExpr); !next.IsZero() {
			nextBak = next.UTC().Format(time.RFC3339)
		}
	case m.running && m.schedule > 0:
		if !m.nextRun.IsZero() {
			nextBak = m.nextRun.UTC().Format(time.RFC3339)
		}
	}

	detail := ScheduleDetail{
		Enabled:    m.running,
		Interval:   simplifyInterval(m.schedule),
		Keep:       m.keepCount,
		Provider:   provider,
		LastBackup: lastBak,
		NextBackup: nextBak,
	}
	if m.cronExpr != "" {
		detail.Cron = m.cronExpr
		detail.Interval = ""
	}
	return detail
}

// archiveAndUpload writes a gzipped-tar to a temp file (via addEntries
// → tar writer), uploads it to the provider as filename, and returns the
// final archive size. Cleanup (close handles, remove temp file) is
// fully internal — callers do not need to chain defers.
//
// The three callers (CreateBackup, RestoreBackup's reverse pair via
// pruneOld, CreateDomainBackup) used to repeat ~30 lines of "create
// temp, open gzip+tar, write entries, close, open for upload, upload,
// cleanup" boilerplate. Refs: refactor.md A25.
//
// dir is where the archive is built, "" for the system's temp directory.
//
// addEntries is the only per-backup callback; the helper does not
// inspect what gets written. If addEntries returns an error the upload
// is skipped and the original error propagates.
func archiveAndUpload(
	ctx context.Context,
	provider StorageProvider,
	dir string,
	filename string,
	addEntries func(tw *tar.Writer) error,
) (size int64, err error) {
	tmpFile, err := os.CreateTemp(dir, stagingPattern)
	if err != nil {
		return 0, fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTemp := func() {
		if rmErr := os.Remove(tmpPath); rmErr != nil && !os.IsNotExist(rmErr) {
			// Logged by caller on error paths; best-effort here for the success path
		}
	}
	defer cleanupTemp()

	gw := gzip.NewWriter(tmpFile)
	tw := tar.NewWriter(gw)

	// Defer in reverse close order; finalize() flushes both writers and
	// the underlying file. On the success path we still call it via the
	// explicit finalize() invocation below so we can stat() the file.
	closeOnce := false
	finalize := func() error {
		if closeOnce {
			return nil
		}
		closeOnce = true
		if cerr := tw.Close(); cerr != nil {
			gw.Close()
			tmpFile.Close()
			return fmt.Errorf("finalize tar: %w", cerr)
		}
		if cerr := gw.Close(); cerr != nil {
			tmpFile.Close()
			return fmt.Errorf("finalize gzip: %w", cerr)
		}
		return tmpFile.Close()
	}
	defer finalize()
	if err := addEntries(tw); err != nil {
		return 0, err
	}

	if err := finalize(); err != nil {
		return 0, err
	}

	stat, err := os.Stat(tmpPath)
	if err != nil {
		return 0, fmt.Errorf("stat backup file: %w", err)
	}
	size = stat.Size()

	if local, ok := provider.(*LocalProvider); ok && dir != "" && filepath.Clean(dir) == filepath.Clean(local.dir) {
		// Built where it belongs: a second copy would need its space twice.
		if err := local.publish(tmpPath, filename); err != nil {
			return 0, fmt.Errorf("upload backup: %w", err)
		}
		return size, nil
	}

	f, err := os.Open(tmpPath)
	if err != nil {
		return 0, fmt.Errorf("open backup for upload: %w", err)
	}
	defer f.Close()

	// The upload is bounded by progress: it is abandoned only after
	// opIdleTimeout without a byte read, however long the archive took to
	// build or the transfer takes (F9810).
	upCtx, touch, _, cancelUp := newIdleContext(ctx, opIdleTimeout)
	defer cancelUp()
	if err := provider.Upload(upCtx, filename, &progressReader{r: f, touch: touch, file: f}); err != nil {
		return 0, fmt.Errorf("upload backup: %w", err)
	}
	return size, nil
}
