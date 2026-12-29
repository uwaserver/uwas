package migrate

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
)

// LargeTempDir is where dumps and extracted archives go. /tmp is memory on
// several distributions (tmpfs); /var/tmp is on disk, made for large files
// (F73556). A TMPDIR set for UWAS wins.
func LargeTempDir() string {
	if os.Getenv("TMPDIR") == "" {
		if f, err := os.CreateTemp("/var/tmp", "uwas-probe-*"); err == nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
			return "/var/tmp"
		}
	}
	return os.TempDir()
}

// dumpFile holds a database dump on its way from one client to the other. In
// memory, a database larger than the free memory ended UWAS and with it every
// site (F73552).
type dumpFile struct{ *os.File }

// newDumpFile creates the file under a unique, owner-only name.
func newDumpFile(dbName string) (dumpFile, error) {
	f, err := os.CreateTemp(tempDirFn(), "uwas-migrate-"+safeMigratePrefix(dbName)+"-*.sql")
	return dumpFile{f}, err
}

func (d dumpFile) discard() {
	_ = d.Close()
	_ = os.Remove(d.Name())
}

func (d dumpFile) size() int64 {
	info, err := d.Stat()
	if err != nil {
		return 0
	}
	return info.Size()
}

// fill replaces the content with what cmd prints and rewinds the file. The
// error carries cmd's messages, as from exec's Output.
func (d dumpFile) fill(cmd *exec.Cmd) error {
	if _, err := d.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := d.Truncate(0); err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = d.File, &stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			ee.Stderr = stderr.Bytes()
		}
		return err
	}
	_, err := d.Seek(0, io.SeekStart)
	return err
}
