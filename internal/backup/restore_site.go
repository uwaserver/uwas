package backup

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strings"

	"github.com/uwaserver/uwas/internal/database"
)

// SiteArchive is what a site archive (uwas-domain-*) holds. It may come from
// remote storage, so it only describes: where its content goes is decided by
// the caller, from the configuration of this server.
type SiteArchive struct {
	WPConfig []byte   // site/wp-config.php; nil when there is none
	Dumps    []string // names of the databases dumped
	HasPHP   bool
	HasIndex bool // site/index.html
}

// SiteTarget is where the content of a site archive goes.
type SiteTarget struct {
	Root         string
	KeepWPConfig bool // leave the wp-config.php in Root as it is

	// Dump names the dump to import, "" for none, into Database on this
	// machine's server or in the UWAS container named.
	Dump, Database, Container string
}

// siteArchiveNameRE takes the time from the right: a host may hold "-". Names
// made before F3500 have no fraction.
var siteArchiveNameRE = regexp.MustCompile(`^uwas-domain-(.+)-\d{8}-\d{6}(?:\.\d+)?\.tar\.gz$`)

// SiteArchiveIsFor reports whether name is a site archive made for host.
func SiteArchiveIsFor(name, host string) bool {
	m := siteArchiveNameRE.FindStringSubmatch(name)
	return m != nil && m[1] == backupNameLabel(host)
}

// RestoreSiteBackup puts the files and the database of a site archive back.
// The archive is fetched and read to its end before plan is called, and nothing
// is written before plan agrees: a broken archive shows only at its end, where
// the database is, and must not leave a site half restored. The domain's
// configuration is not restored. skipped is as in RestoreBackupReport.
func (m *BackupManager) RestoreSiteBackup(name, provider string, plan func(SiteArchive) (SiteTarget, error)) (skipped []string, err error) {
	if !siteArchiveNameRE.MatchString(name) {
		return nil, requestErrorf("%s is not a site backup", name)
	}
	return collectSkipped(func(skip func(string)) error {
		return m.restoreBackup(name, provider, skip, plan)
	})
}

// openSiteArchive spools the archive in body, reads all of it and asks plan.
func (m *BackupManager) openSiteArchive(body io.Reader, maxTotalSize int64, plan func(SiteArchive) (SiteTarget, error)) (spool, SiteTarget, error) {
	file, err := newSpool(m.stagingDir())
	if err != nil {
		return file, SiteTarget{}, fmt.Errorf("store backup: %w", err)
	}
	target, err := func() (SiteTarget, error) {
		if _, err := io.Copy(file, body); err != nil {
			return SiteTarget{}, fmt.Errorf("download backup: %w", err)
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return SiteTarget{}, err
		}
		found, err := readSiteArchive(file, maxTotalSize)
		if err != nil {
			return SiteTarget{}, fmt.Errorf("nothing was restored: %w", err)
		}
		target, err := plan(found)
		if err != nil {
			return SiteTarget{}, err
		}
		_, err = file.Seek(0, io.SeekStart)
		return target, err
	}()
	if err != nil {
		file.discard()
	}
	return file, target, err
}

func readSiteArchive(r io.Reader, maxTotalSize int64) (SiteArchive, error) {
	var found SiteArchive
	gr, err := gzip.NewReader(r)
	if err != nil {
		return found, fmt.Errorf("gzip reader: %w", err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	var total int64
	files := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return found, fmt.Errorf("read tar: %w", err)
		}
		if total += hdr.Size; total > maxTotalSize {
			return found, fmt.Errorf("backup exceeds max total size limit (%d bytes); raise global.backup.max_total_size", maxTotalSize)
		}
		if rel, ok := strings.CutPrefix(hdr.Name, "site/"); ok && hdr.Typeflag == tar.TypeReg {
			files = true
			found.HasPHP = found.HasPHP || strings.HasSuffix(rel, ".php")
			found.HasIndex = found.HasIndex || rel == "index.html"
			if rel == "wp-config.php" && hdr.Size <= 1<<20 {
				if found.WPConfig, err = io.ReadAll(tr); err != nil {
					return found, fmt.Errorf("read tar: %w", err)
				}
			}
		} else if db, ok := siteDumpName(hdr); ok {
			found.Dumps = append(found.Dumps, db)
		}
	}
	// The checksum stands after the last entry.
	if _, err := io.Copy(io.Discard, gr); err != nil {
		return found, fmt.Errorf("read backup: %w", err)
	}
	if !files && len(found.Dumps) == 0 {
		return found, errors.New("the backup holds no site")
	}
	return found, nil
}

func siteDumpName(hdr *tar.Header) (string, bool) {
	dir, file := path.Split(hdr.Name)
	db, ok := strings.CutSuffix(file, ".sql")
	return db, ok && dir == "database/" && hdr.Typeflag == tar.TypeReg
}

// restoreSiteDump imports the dump tr stands at.
func (m *BackupManager) restoreSiteDump(tr io.Reader, to SiteTarget) error {
	dump, err := newSpool(m.stagingDir())
	if err == nil {
		defer dump.discard()
		if _, err = io.Copy(dump, tr); err == nil {
			err = importSiteDumpFunc(to.Container, to.Database, dump.File)
		}
	}
	if err != nil {
		return fmt.Errorf("the files were restored, but the database %s was not: %w", to.Database, err)
	}
	return nil
}

// importSiteDumpFunc can be replaced in tests.
var importSiteDumpFunc = importSiteDump

// importSiteDump is the counterpart of dumpSiteDatabase. Unlike the import of a
// full backup it writes to one database: a dump that names another is refused.
func importSiteDump(container, dbName string, dump *os.File) error {
	if container != "" {
		if _, err := dump.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return database.DockerDBImportFrom(container, dbName, dump)
	}
	if !database.ValidDBIdentifier(dbName) {
		return fmt.Errorf("invalid database name %q", dbName)
	}
	if err := database.CheckDumpFile(dbName, dump); err != nil {
		return err
	}
	bin, err := lookClient("mysql", "mariadb")
	if err != nil {
		return errNoImportClient
	}
	// The server the dump was taken from (UWAS_DB_*). --binary-mode: see
	// importDatabaseDumpReal.
	cmd := exec.Command(bin, append(append([]string{"--binary-mode"}, mysqlConnectArgs()...), dbName)...)
	cmd.Env = mysqlConnectEnv()
	cmd.Stdin = dump
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("mysql import failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
