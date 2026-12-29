package backup

import (
	"archive/tar"
	"io"
	"os"
	"path/filepath"
	"time"
)

// stagingPattern names the files a backup or restore builds up on disk. The
// local provider lists only *.tar.gz, so they never show up as backups.
const stagingPattern = ".staging-*"

// stagingDir returns where archives and database dumps are built: the local
// backup directory, made for files of that size. The system's temp directory is
// memory on several distributions (tmpfs), where a backup larger than half of it
// always failed (F73556). It is still used when TMPDIR names one, or when the
// backup directory takes no files.
func (m *BackupManager) stagingDir() string {
	if os.Getenv("TMPDIR") != "" {
		return ""
	}
	local, ok := m.provider("local").(*LocalProvider)
	if !ok || local.dir == "" {
		return ""
	}
	if err := os.MkdirAll(local.dir, 0o700); err != nil {
		return ""
	}
	probe, err := os.CreateTemp(local.dir, stagingPattern)
	if err != nil {
		return ""
	}
	_ = probe.Close()
	_ = os.Remove(probe.Name())
	// What a killed run left behind; no reboot empties this directory.
	left, _ := filepath.Glob(filepath.Join(local.dir, stagingPattern))
	for _, path := range left {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > staleStaging {
			_ = os.Remove(path)
		}
	}
	return local.dir
}

const staleStaging = 48 * time.Hour

// spool is a database dump on its way into or out of an archive.
type spool struct{ *os.File }

func newSpool(dir string) (spool, error) {
	f, err := os.CreateTemp(dir, stagingPattern)
	return spool{f}, err
}

func (s spool) discard() {
	_ = s.Close()
	_ = os.Remove(s.Name())
}

// addToTar archives the dump under name; an empty one is left out.
func (s spool) addToTar(tw *tar.Writer, name string) error {
	info, err := s.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	if _, err := s.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Size: info.Size(), Mode: 0o644, ModTime: time.Now()}); err != nil {
		return err
	}
	_, err = io.Copy(tw, s.File)
	return err
}
