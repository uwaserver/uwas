package backup

import (
	"archive/tar"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// envRef and expandEnv mirror config.expandEnvVars, which is not exported:
// ${NAME} and ${NAME:-fallback}, an unset ${NAME} left as written.
var envRef = regexp.MustCompile(`\$\{([^}]+)\}`)

func expandEnv(s string) string {
	return envRef.ReplaceAllStringFunc(s, func(match string) string {
		name, fallback, hasFallback := strings.Cut(match[2:len(match)-1], ":-")
		if v, ok := os.LookupEnv(name); ok && (v != "" || !hasFallback) {
			return v
		}
		if hasFallback {
			return fallback
		}
		return match
	})
}

// domainConfigFiles lists the domain files the loader reads for configPath: the
// domains_dir directory, or the domains.d next to the config without one, and
// the include patterns. domainsDir is the directory the manager was given. The
// error names what could not be read; the list then holds the rest.
func domainConfigFiles(configPath, domainsDir string) ([]string, error) {
	configPath, err := filepath.Abs(configPath)
	if err != nil {
		return nil, err
	}
	baseDir := filepath.Dir(configPath)
	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		return filepath.Join(baseDir, p)
	}
	dirs := []string{filepath.Join(baseDir, "domains.d")}
	if domainsDir != "" {
		if abs, err := filepath.Abs(domainsDir); err == nil {
			dirs = append(dirs, abs)
		}
	}
	var files []string
	var errs []error
	raw, err := os.ReadFile(configPath)
	if err != nil {
		errs = append(errs, err)
	}
	var doc struct {
		DomainsDir string   `yaml:"domains_dir"`
		Include    []string `yaml:"include"`
	}
	if err := yaml.Unmarshal([]byte(expandEnv(string(raw))), &doc); err != nil {
		errs = append(errs, fmt.Errorf("%s: domains_dir and include not read: %w", configPath, err))
	}
	if doc.DomainsDir != "" {
		dirs = append(dirs, resolve(doc.DomainsDir))
	}
	for _, pattern := range doc.Include {
		matches, err := filepath.Glob(resolve(pattern))
		if err != nil {
			errs = append(errs, fmt.Errorf("include %q: %w", pattern, err))
		}
		files = append(files, matches...)
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() && !strings.HasPrefix(name, ".") && (strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")) {
				files = append(files, filepath.Join(dir, name))
			}
		}
	}
	files = slices.DeleteFunc(files, func(f string) bool { return f == configPath })
	slices.Sort(files)
	return slices.Compact(files), errors.Join(errs...)
}

// addConfigFiles archives what the main config needs besides itself: the .env
// next to it and the domain files outside domainsDir, which is archived as a
// whole (F73104). The names are those of the CLI backup: the path relative to
// the config directory, or external/<absolute path> for a file outside it.
// It reports whether everything could be added.
func (m *BackupManager) addConfigFiles(tw *tar.Writer, configPath, domainsDir string) bool {
	complete := true
	baseDir := filepath.Dir(configPath)
	if err := addFileToTar(tw, filepath.Join(baseDir, ".env"), "config/.env"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.logger.Warn("backup: failed to add .env", "error", err)
		complete = false
	}
	files, err := domainConfigFiles(configPath, domainsDir)
	if err != nil {
		m.logger.Warn("backup: domain files may be missing from the backup", "error", err)
		complete = false
	}
	if abs, err := filepath.Abs(baseDir); err == nil {
		baseDir = abs
	}
	for _, f := range files {
		name := ""
		if domainsDir != "" && IsInsideDir(f, domainsDir) {
			// The directory walk leaves symlinks out, the loader follows them
			// (F73461).
			if fi, err := os.Lstat(f); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
				continue
			}
			abs, err := filepath.Abs(domainsDir)
			if err != nil {
				continue
			}
			if fi, err := os.Stat(f); err == nil && !fi.Mode().IsRegular() {
				continue // reading a linked directory would break the archive
			}
			name = "domains.d/" + filepath.ToSlash(strings.TrimPrefix(f, abs+string(filepath.Separator)))
		} else if rel, err := filepath.Rel(baseDir, f); err == nil && filepath.IsLocal(rel) {
			name = "config/" + filepath.ToSlash(rel)
		} else {
			name = "config/external/" + strings.TrimPrefix(filepath.ToSlash(f[len(filepath.VolumeName(f)):]), "/")
			m.logger.Warn("backup: domain file is outside the config directory; a restore puts it under external/, move it back by hand", "path", f)
		}
		if err := addFileToTar(tw, f, name); err != nil {
			m.logger.Warn("backup: failed to add domain file", "path", f, "error", err)
			complete = false
		}
	}
	return complete
}

// siteConfig returns the config of the site host, wherever the loader takes it
// from: a file of its own as it is, or only the site's entry from a domains
// list, which may hold other sites and, in the main config, UWAS's own
// credentials. nil means that no file defines the site.
func (m *BackupManager) siteConfig(configPath, domainsDir, host string) []byte {
	if configPath == "" {
		return nil
	}
	files, err := domainConfigFiles(configPath, domainsDir)
	if err != nil {
		m.logger.Warn("backup: domain files not fully searched", "domain", host, "error", err)
	}
	for _, f := range append(files, configPath) {
		raw, err := os.ReadFile(f)
		if err != nil {
			m.logger.Warn("backup: domain file not searched", "path", f, "error", err)
			continue
		}
		var doc struct {
			Host    string           `yaml:"host"`
			Domains []map[string]any `yaml:"domains"`
		}
		// As written, so that ${VAR} stays a reference; a file that is YAML
		// only once expanded is taken expanded.
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			if err := yaml.Unmarshal([]byte(expandEnv(string(raw))), &doc); err != nil {
				m.logger.Warn("backup: domain file not searched", "path", f, "error", err)
				continue
			}
		}
		if f != configPath && strings.EqualFold(expandEnv(doc.Host), host) {
			return raw
		}
		for _, d := range doc.Domains {
			if h, _ := d["host"].(string); strings.EqualFold(expandEnv(h), host) {
				if out, err := yaml.Marshal(d); err == nil {
					return out
				}
			}
		}
	}
	return nil
}

// addBytesToTar adds data as a regular, owner-only file.
func addBytesToTar(tw *tar.Writer, data []byte, name string) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Mode: 0o600, ModTime: time.Now()}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}
