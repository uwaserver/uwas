package cli

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/pathsafe"
)

// BackupCommand creates a backup archive of UWAS config and certs.
type BackupCommand struct{}

func (b *BackupCommand) Name() string        { return "backup" }
func (b *BackupCommand) Description() string { return "Backup config and certificates" }

func (b *BackupCommand) Help() string {
	return `Flags:
  --output string   Path for the backup archive (default "uwas-backup-<timestamp>.tar.gz")
  -c, --config string  Path to config file (default: found the way 'uwas serve' finds it)
  --certs string    Path to certificates directory (default: global.acme.storage
                    from the config, else "/var/lib/uwas/certs")

Examples:
  uwas backup --output /tmp/backup.tar.gz
  uwas backup -c /etc/uwas/uwas.yaml --output backup.tar.gz`
}

func (b *BackupCommand) Run(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	output := fs.String("output", "", "output path for backup archive")
	configPath := fs.String("c", "", "path to config file")
	fs.StringVar(configPath, "config", "", "path to config file (same as -c)")
	certsDir := fs.String("certs", "", "path to certificates directory (default: global.acme.storage from the config)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	// Without -c, look where serve, config and the other commands look
	// (./uwas.yaml, ./.uwas, ~/.uwas, /etc/uwas). A fixed ./uwas.yaml made a
	// backup taken from any other directory of an installed server contain no
	// configuration at all (F52603).
	if *configPath == "" {
		if p, ok := findConfig(""); ok {
			*configPath = p
		} else {
			*configPath = "uwas.yaml"
		}
	}

	if *certsDir == "" {
		// A fixed directory left every certificate and the ACME account key of a
		// server that stores them elsewhere out of the archive (F73039).
		*certsDir = certStorageFromConfig(*configPath)
	}

	if *output == "" {
		*output = fmt.Sprintf("uwas-backup-%s.tar.gz", time.Now().Format("20060102-150405"))
	}

	n, left, err := writeBackup(*output, *configPath, *certsDir)
	if err != nil {
		return err
	}
	// An archive with nothing in it is not a backup. It used to be reported as
	// "Backup created (0 files)" with exit code 0 when the config was not found
	// and the certificate directory was empty (F52603).
	if n == 0 {
		return fmt.Errorf("nothing to back up: no configuration at %s and no certificates in %s (use -c and --certs)", *configPath, *certsDir)
	}
	fmt.Printf("Backup created: %s (%d files)\n", *output, n)
	// The archive is kept, but a cron job must not take it for a good one (F73847).
	if left > 0 {
		return fmt.Errorf("the backup is incomplete: %d item(s) are missing from it, see the warnings above", left)
	}
	return nil
}

// defaultCertsDir is the loader's default for global.acme.storage.
const defaultCertsDir = "/var/lib/uwas/certs"

// certStorageFromConfig returns the directory the server keeps certificates in
// for the config at path. The service runs in the config directory, so a
// relative setting is resolved there.
func certStorageFromConfig(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return defaultCertsDir
	}
	var doc struct {
		Global struct {
			ACME struct {
				Storage string `yaml:"storage"`
			} `yaml:"acme"`
		} `yaml:"global"`
	}
	if err := yaml.Unmarshal([]byte(expandConfigEnv(string(raw))), &doc); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %s: global.acme.storage not read, using %s: %v\n", path, defaultCertsDir, err)
		return defaultCertsDir
	}
	dir := doc.Global.ACME.Storage
	if dir == "" {
		return defaultCertsDir
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(filepath.Dir(path), dir)
	}
	return filepath.Clean(dir)
}

// domainsDirFromConfig returns the directory the config at path loads domain
// files from.
func domainsDirFromConfig(path string) string {
	var doc struct {
		DomainsDir string `yaml:"domains_dir"`
	}
	if raw, err := os.ReadFile(path); err == nil {
		_ = yaml.Unmarshal([]byte(expandConfigEnv(string(raw))), &doc)
	}
	switch {
	case doc.DomainsDir == "":
		return filepath.Join(filepath.Dir(path), "domains.d")
	case filepath.IsAbs(doc.DomainsDir):
		return filepath.Clean(doc.DomainsDir)
	}
	return filepath.Join(filepath.Dir(path), doc.DomainsDir)
}

func createBackup(output, configPath, certsDir string) error {
	n, err := createBackupCount(output, configPath, certsDir)
	if err != nil {
		return err
	}
	fmt.Printf("Backup created: %s (%d files)\n", output, n)
	return nil
}

func createBackupCount(output, configPath, certsDir string) (int, error) {
	n, _, err := writeBackup(output, configPath, certsDir)
	return n, err
}

// writeBackup writes the archive and returns how many files it holds and how
// many files or directories it had to leave out.
//
// It is written next to output and renamed once complete: a failed run left a
// partial archive there, or in place of the good one it had truncated
// (F73710). A device, a pipe or a link is written directly.
func writeBackup(output, configPath, certsDir string) (n, left int, err error) {
	target := output
	if st, statErr := os.Lstat(output); errors.Is(statErr, fs.ErrNotExist) || (statErr == nil && st.Mode().IsRegular()) {
		// A directory that takes no new file may still hold a writable output.
		if tmp, tmpErr := os.CreateTemp(filepath.Dir(output), "."+filepath.Base(output)+".tmp-*"); tmpErr == nil {
			tmp.Close()
			target = tmp.Name()
			defer func() {
				if err == nil && n > 0 {
					if err = os.Rename(target, output); err == nil {
						return
					}
					n, err = 0, fmt.Errorf("create backup file: %w", err)
				}
				_ = os.Remove(target)
			}()
		}
	}
	// The archive bundles the config (API key, secrets) and TLS private keys,
	// so it must not be readable by other local users (os.Create gives 0644).
	outFile, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, 0, fmt.Errorf("create backup file: %w", err)
	}
	defer outFile.Close()
	// Tighten a pre-existing wider file, but only a regular one: devices and
	// pipes (/dev/null, /dev/stdout) cannot or need not be chmod'ed, and a
	// filesystem that refuses chmod (vfat, cifs) must not make the backup fail.
	if st, err := outFile.Stat(); err == nil && st.Mode().IsRegular() {
		if err := outFile.Chmod(0o600); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not restrict %s to owner-only: %v\n", output, err)
		}
	}

	gw := gzip.NewWriter(outFile)
	tw := tar.NewWriter(gw)

	var fileCount int

	// Add main config file
	if err := addFileToTar(tw, configPath, "config/"+filepath.Base(configPath)); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return 0, 0, fmt.Errorf("add config: %w", err)
		}
		if _, err := fmt.Fprintf(os.Stderr, "warning: config file not found: %s\n", configPath); err != nil {
			// stderr broken — nothing we can do
		}
		left++
	} else {
		fileCount++
		// The credentials file next to it: UWAS_ADMIN_KEY for the CLI and what
		// the config refers to as ${VAR} (F73071).
		if err := addFileToTar(tw, filepath.Join(filepath.Dir(configPath), ".env"), "config/.env"); err == nil {
			fileCount++
		} else if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "warning: could not add .env: %v\n", err)
			left++
		}
	}

	// Add the per-domain files the config loads
	absConfig, err := filepath.Abs(configPath)
	if err != nil {
		return 0, 0, fmt.Errorf("resolve %s: %w", configPath, err)
	}
	domainFiles, unread := domainConfigFiles(absConfig)
	left += unread
	for _, src := range domainFiles {
		name := domainFileTarName(absConfig, src)
		if err := addFileToTarWithin(tw, src, name, filepath.Dir(src)); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not add %s: %v\n", src, err)
			if isLoss(err) {
				left++
			}
			continue
		}
		fileCount++
		if strings.HasPrefix(name, "config/external/") {
			fmt.Fprintf(os.Stderr, "warning: %s is outside the config directory; restore puts it under %s, move it back by hand\n", src, strings.TrimPrefix(name, "config/"))
		}
	}

	// Add TLS certificates
	if info, err := os.Stat(certsDir); err == nil && info.IsDir() {
		err := filepath.Walk(certsDir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: could not read %s: %v\n", path, err) // F73711
				if isLoss(err) {
					left++
				}
				return nil
			}
			if info.IsDir() {
				return nil
			}
			relPath, _ := filepath.Rel(certsDir, path)
			tarPath := "certs/" + filepath.ToSlash(relPath)
			if err := addFileToTarWithin(tw, path, tarPath, certsDir); err != nil {
				fmt.Fprintln(os.Stderr, "warning: could not add", path, ":", err)
				if isLoss(err) {
					left++
				}
			} else {
				fileCount++
			}
			return nil
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: error walking certs dir: %v\n", err)
			left++
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "warning: could not read the certificates: %v\n", err)
		left++
	}

	if err := tw.Close(); err != nil {
		gw.Close()
		return 0, 0, fmt.Errorf("finalize tar: %w", err)
	}
	if err := gw.Close(); err != nil {
		return 0, 0, fmt.Errorf("finalize gzip: %w", err)
	}

	return fileCount, left, nil
}

// errNotRegular is a directory, link to one or device among the files to add.
var errNotRegular = errors.New("not a regular file")

// isLoss tells whether err kept something out of the archive that a restore
// would miss: not a dangling link, a file deleted meanwhile or a special file.
func isLoss(err error) bool {
	return !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errNotRegular)
}

// domainConfigFiles lists the domain files the loader reads for configPath (absolute):
// domains.d next to it, the domains_dir directory and the include patterns.
// Only domains.d used to be archived, so a restore silently lost every site
// configured through the other two (F72790).
//
// unread counts what could not be read: the config or a directory.
func domainConfigFiles(configPath string) (files []string, unread int) {
	baseDir := filepath.Dir(configPath)
	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		return filepath.Join(baseDir, p)
	}
	dirs := []string{filepath.Join(baseDir, "domains.d")}
	if raw, err := os.ReadFile(configPath); err == nil {
		var doc struct {
			DomainsDir string   `yaml:"domains_dir"`
			Include    []string `yaml:"include"`
		}
		if err := yaml.Unmarshal([]byte(expandConfigEnv(string(raw))), &doc); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s: domains_dir and include not read: %v\n", configPath, err)
			unread++
		}
		if doc.DomainsDir != "" {
			dirs = append(dirs, resolve(doc.DomainsDir))
		}
		for _, pattern := range doc.Include {
			matches, _ := filepath.Glob(resolve(pattern))
			files = append(files, matches...)
		}
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "warning: could not read %s: %v\n", dir, err)
				unread++
			}
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || (!strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml")) {
				continue
			}
			files = append(files, filepath.Join(dir, name))
		}
	}
	slices.Sort(files)
	return slices.Compact(files), unread
}

// domainFileTarName is the archive name of a domain file: its path relative to
// the config directory, or external/<absolute path> when it lies outside,
// where restore must not write.
func domainFileTarName(configPath, src string) string {
	if rel, err := filepath.Rel(filepath.Dir(configPath), src); err == nil && filepath.IsLocal(rel) {
		return "config/" + filepath.ToSlash(rel)
	}
	src = src[len(filepath.VolumeName(src)):]
	return "config/external/" + strings.TrimPrefix(filepath.ToSlash(src), "/")
}

func addFileToTar(tw *tar.Writer, srcPath, tarName string) error {
	return addFileToTarWithin(tw, srcPath, tarName, "")
}

func addFileToTarWithin(tw *tar.Writer, srcPath, tarName, base string) error {
	file, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", srcPath, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat %s: %w", srcPath, err)
	}
	if base != "" && !pathsafe.OpenedWithin(base, srcPath, file) {
		return fmt.Errorf("%s resolves outside backup source", srcPath)
	}
	// Decide before the header goes out: a directory (a symlink to one is
	// not walked into) or other special file would announce its stat size
	// and then supply no data, leaving the archive unable to be finished.
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: %w", srcPath, errNotRegular)
	}

	header := &tar.Header{
		Name:    tarName,
		Size:    info.Size(),
		Mode:    int64(info.Mode()),
		ModTime: info.ModTime(),
	}

	if err := tw.WriteHeader(header); err != nil {
		return fmt.Errorf("write tar header for %s: %w", tarName, err)
	}

	if _, err := io.Copy(tw, file); err != nil {
		return fmt.Errorf("copy %s to tar: %w", srcPath, err)
	}
	return nil
}

// RestoreCommand restores from a backup archive.
type RestoreCommand struct{}

func (r *RestoreCommand) Name() string        { return "restore" }
func (r *RestoreCommand) Description() string { return "Restore config and certificates from backup" }

func (r *RestoreCommand) Help() string {
	return `Flags:
  --input string    Path to the backup archive (required)
  --config-dir string  Destination for config files (default "/etc/uwas")
  --certs-dir string   Destination for certificates (default "/var/lib/uwas/certs")

Examples:
  uwas restore --input /tmp/backup.tar.gz
  uwas restore --input backup.tar.gz --config-dir /etc/uwas --certs-dir /var/lib/uwas/certs`
}

func (r *RestoreCommand) Run(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	input := fs.String("input", "", "path to backup archive")
	configDir := fs.String("config-dir", "/etc/uwas", "destination for config files")
	certsDir := fs.String("certs-dir", "/var/lib/uwas/certs", "destination for certificates")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if *input == "" {
		return fmt.Errorf("--input is required")
	}

	return restoreBackup(*input, *configDir, *certsDir)
}

func restoreBackup(input, configDir, certsDir string) error {
	file, err := os.Open(input)
	if err != nil {
		return fmt.Errorf("open backup: %w", err)
	}
	defer file.Close()

	gr, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("decompress backup: %w", err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("create config destination: %w", err)
	}
	configRoot, err := os.OpenRoot(configDir)
	if err != nil {
		return fmt.Errorf("open config destination: %w", err)
	}
	defer configRoot.Close()
	if err := os.MkdirAll(certsDir, 0755); err != nil {
		return fmt.Errorf("create certificates destination: %w", err)
	}
	certsRoot, err := os.OpenRoot(certsDir)
	if err != nil {
		return fmt.Errorf("open certificates destination: %w", err)
	}
	defer certsRoot.Close()

	// Entries are staged next to their destination and only renamed into place
	// once the whole archive has been read: a truncated or corrupt backup must
	// not leave the live config or a TLS key half-overwritten (F8010).
	type staged struct {
		root           *os.Root
		tmp, rel, dest string
	}
	var pending []staged
	cleanup := func() {
		for _, st := range pending {
			_ = st.root.Remove(st.tmp)
		}
	}

	domainFiles := false
	left := map[string]int{} // entries this command does not restore, by directory
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			cleanup()
			return fmt.Errorf("read tar: %w", err)
		}
		// Only regular files are restored; directory, link and device entries
		// would otherwise be created as (truncated) plain files.
		if header.Typeflag != tar.TypeReg {
			continue
		}

		// Determine destination based on archive path prefix
		var destPath string
		var baseDir string
		var destRoot *os.Root
		switch {
		case strings.HasPrefix(header.Name, "config/"), strings.HasPrefix(header.Name, "domains.d/"):
			// The dashboard's archives keep the domain files in domains.d/ (F73712).
			domainFiles = domainFiles || strings.HasPrefix(header.Name, "domains.d/")
			relPath := strings.TrimPrefix(header.Name, "config/")
			destPath = filepath.Join(configDir, relPath)
			baseDir = configDir
			destRoot = configRoot
		case strings.HasPrefix(header.Name, "certs/"):
			relPath := strings.TrimPrefix(header.Name, "certs/")
			destPath = filepath.Join(certsDir, relPath)
			baseDir = certsDir
			destRoot = certsRoot
		default:
			dir, _, _ := strings.Cut(header.Name, "/")
			left[dir]++
			continue
		}

		// Validate path to prevent traversal
		destPath = filepath.Clean(destPath)
		if !backup.IsInsideDir(destPath, baseDir) {
			fmt.Fprintf(os.Stderr, "warning: skipping traversal path: %s\n", header.Name)
			continue
		}
		relPath, err := filepath.Rel(baseDir, destPath)
		if err != nil {
			cleanup()
			return fmt.Errorf("resolve restore path %s: %w", header.Name, err)
		}

		// Root methods enforce containment during the operation, including when
		// an existing parent component is a symlink changed after validation.
		if err := destRoot.MkdirAll(filepath.Dir(relPath), 0755); err != nil {
			cleanup()
			return fmt.Errorf("create dir for %s: %w", destPath, err)
		}

		// Write the entry to a sibling temp file (exclusive create, so a
		// planted link at the temp name is never followed).
		tmpPath := relPath + ".uwas-restore"
		_ = destRoot.Remove(tmpPath)
		// Replacing a file keeps its permissions (a hardened 0600 config or key
		// must not become whatever the archive recorded); a new file takes the
		// archive's mode minus anything beyond rwxr-xr-x (F8300).
		mode := os.FileMode(header.Mode) & 0o755
		if info, lerr := destRoot.Lstat(relPath); lerr == nil && info.Mode().IsRegular() {
			mode = info.Mode().Perm()
		}
		outFile, err := destRoot.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			cleanup()
			return fmt.Errorf("create %s: %w", destPath, err)
		}
		if err := outFile.Chmod(mode); err != nil {
			outFile.Close()
			_ = destRoot.Remove(tmpPath)
			cleanup()
			return fmt.Errorf("chmod %s: %w", destPath, err)
		}
		// A member named twice (tar --append) shares this temp file, which was
		// just recreated above: keep only the last copy, as tar itself does,
		// or the install loop would rename the same temp twice and drop every
		// member after it.
		kept := pending[:0]
		for _, st := range pending {
			if st.root != destRoot || st.rel != relPath {
				kept = append(kept, st)
			}
		}
		pending = append(kept, staged{destRoot, tmpPath, relPath, destPath})

		// Limit copy to prevent decompression bombs
		if _, err := io.Copy(outFile, io.LimitReader(tr, header.Size)); err != nil {
			outFile.Close()
			cleanup()
			return fmt.Errorf("write %s: %w", destPath, err)
		}
		if err := outFile.Close(); err != nil {
			cleanup()
			return fmt.Errorf("write %s: %w", destPath, err)
		}
	}

	// tar stops at its end-of-archive marker; drain the rest so gzip verifies
	// its trailer (CRC and length) before anything is installed.
	if _, err := io.Copy(io.Discard, gr); err != nil {
		cleanup()
		return fmt.Errorf("verify backup: %w", err)
	}

	fileCount := 0
	mainConfig, certs := "", false
	for i, st := range pending {
		if err := st.root.Rename(st.tmp, st.rel); err != nil {
			for _, rest := range pending[i:] {
				_ = rest.root.Remove(rest.tmp)
			}
			return fmt.Errorf("install %s: %w", st.dest, err)
		}
		fileCount++
		if st.root == certsRoot {
			certs = true
		} else if ext := filepath.Ext(st.rel); mainConfig == "" && filepath.Dir(st.rel) == "." && (ext == ".yaml" || ext == ".yml") {
			mainConfig = st.dest // the archive's first config file
		}
	}
	// The destination is not taken from the archive: it could name any
	// directory. Say where the server will look instead (F73039).
	if certs && mainConfig != "" {
		if want := certStorageFromConfig(mainConfig); want != filepath.Clean(certsDir) {
			fmt.Fprintf(os.Stderr, "warning: certificates were restored to %s, but the restored configuration keeps them in %s; restore again with --certs-dir %s if this server uses that directory\n", certsDir, want, want)
		}
	}

	if domainFiles && mainConfig != "" {
		if want := domainsDirFromConfig(mainConfig); want != filepath.Join(filepath.Clean(configDir), "domains.d") {
			fmt.Fprintf(os.Stderr, "warning: the domain files were restored to %s, but the restored configuration loads them from %s; move them there\n", filepath.Join(configDir, "domains.d"), want)
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(left)) {
		fmt.Fprintf(os.Stderr, "warning: %s/ was NOT restored (%d files): this command restores the configuration and certificates only; restore the archive from the dashboard, or extract it with tar\n", dir, left[dir])
	}

	fmt.Printf("Restore complete: %d files restored\n", fileCount)
	fmt.Println("Run 'uwas reload' to apply the restored configuration.")
	return nil
}
