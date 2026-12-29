package backup

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

func f73552Manager(t *testing.T, scripts map[string]string) (*BackupManager, string) {
	t.Helper()
	bin, store := t.TempDir(), t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("TMPDIR", "")
	origDocker := dockerDumpFn
	dockerDumpFn = nil
	t.Cleanup(func() { dockerDumpFn = origDocker })
	cfg := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(cfg, []byte("global: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(config.BackupConfig{Enabled: true, Local: config.BackupLocalConfig{Path: store}, Keep: 3}, logger.New("error", "text"))
	m.SetPaths(cfg, "")
	return m, store
}

func f73552Allocated(t *testing.T, run func()) uint64 {
	t.Helper()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	run()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// F73552: a database dump was held in memory, several times over, by a backup
// and by a restore; one larger than the free memory ended UWAS and every site.
func TestDatabaseDumpDoesNotGoThroughMemory(t *testing.T) {
	const size = 48 << 20
	sink := filepath.Join(t.TempDir(), "size")
	m, _ := f73552Manager(t, map[string]string{
		"mysqldump": "head -c 50331648 /dev/zero\n",
		"mysql":     "wc -c > " + sink + "\n",
	})
	var info *BackupInfo
	var err error
	if used := f73552Allocated(t, func() { info, err = m.CreateBackup("local") }); err != nil || used > size/3 {
		t.Errorf("backup of a %d MB dump: err %v, allocated %d MB, want less than a third of the dump", size>>20, err, used>>20)
	}
	if info == nil || len(info.Warnings) > 0 {
		t.Fatalf("control: %+v", info)
	}
	if used := f73552Allocated(t, func() { err = m.RestoreBackup(info.Name, "local") }); err != nil || used > size/3 {
		t.Errorf("restore of a %d MB dump: err %v, allocated %d MB, want less than a third of the dump", size>>20, err, used>>20)
	}
	if b, _ := os.ReadFile(sink); strings.TrimSpace(string(b)) != "50331648" {
		t.Errorf("the client received %q bytes, want the whole dump", b)
	}
}

// F73556: archives were built in the system's temp directory, which is memory
// on several distributions: a backup larger than it always failed.
func TestBackupIsBuiltInTheBackupDirectory(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	store := ""
	var m *BackupManager
	m, store = f73552Manager(t, map[string]string{"mysqldump": "ls -A \"$STORE\" > " + seen + "; echo dump\n"})
	t.Setenv("STORE", store)
	info, err := m.CreateBackup("local")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(seen); !strings.Contains(string(b), ".staging-") {
		t.Errorf("while the backup was built its directory held %q, want the growing archive", b)
	}
	left, _ := os.ReadDir(store)
	if len(left) != 1 || left[0].Name() != info.Name {
		t.Errorf("left in the backup directory: %v, want only %s", left, info.Name)
	}
	if fi, err := os.Stat(filepath.Join(store, info.Name)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("archive mode: %v %v, want 0600", fi, err)
	}
	f, err := os.Open(filepath.Join(store, info.Name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for tr := tar.NewReader(gz); ; {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		found = found || hdr.Name == "databases/native-all-databases.sql"
	}
	if !found {
		t.Error("the archive lacks the database dump")
	}
}

// F73557: symbolic links inside a site are not archived, and nothing said so.
func TestBackupNamesTheLinksItLeavesOut(t *testing.T) {
	m, _ := f73552Manager(t, map[string]string{"mysqldump": "exit 0\n"})
	site := filepath.Join(t.TempDir(), "shop")
	if err := os.MkdirAll(filepath.Join(site, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := m.CreateDomainBackup("a.test", site, "", "local")
	if err != nil || strings.Contains(strings.Join(info.Warnings, " "), "link") {
		t.Fatalf("control: %v %+v", err, info)
	}
	if err := os.Symlink("../storage/app", filepath.Join(site, "public", "storage")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(site, "node_modules", ".bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../x/x.js", filepath.Join(site, "node_modules", ".bin", "x")); err != nil {
		t.Fatal(err)
	}
	if info, err = m.CreateDomainBackup("a.test", site, "", "local"); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(info.Warnings, "\n")
	if !strings.Contains(got, "public/storage -> ../storage/app") || strings.Contains(got, "node_modules") {
		t.Errorf("warnings %q, want the link public/storage named", got)
	}
}
