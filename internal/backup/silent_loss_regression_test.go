//go:build unix

package backup

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73460: one site file over max_file_size (500 MB by default) ended a restore
// where it stood: the sites after it and the databases, which come last, were
// not restored, although the backup had been reported as good.
func TestRestoreGoesOnAfterAnOversizedFile(t *testing.T) {
	imported := ""
	orig := importDatabaseDumpFunc
	importDatabaseDumpFunc = testImportHook(func(data []byte, _ *logger.Logger) error { imported = string(data); return nil })
	t.Cleanup(func() { importDatabaseDumpFunc = orig })

	run := func(video string) (string, []string, error) {
		m, mp := testManager(t)
		m.cfg.MaxFileSize = 8
		www := t.TempDir()
		m.SetPaths(filepath.Join(t.TempDir(), "uwas.yaml"), "")
		m.SetDomainPaths(www, "", nil)
		putFile(t, filepath.Join(www, "a", "video.mp4"), "live")
		mp.files["t.tar.gz"] = buildArchive(t, []tarEntry{
			{name: "sites/a/video.mp4", data: []byte(video), typeflag: tar.TypeReg},
			{name: "sites/b/index.html", data: []byte("b"), typeflag: tar.TypeReg},
			{name: "databases/native-all-databases.sql", data: []byte("dump"), typeflag: tar.TypeReg},
		})
		imported = ""
		skipped, err := m.RestoreBackupReport("t.tar.gz", "mem")
		return www, skipped, err
	}
	www, _, err := run("small")
	if err != nil || fileText(filepath.Join(www, "b", "index.html")) != "b" || imported != "dump" {
		t.Fatalf("control: %v, %q", err, imported)
	}
	t.Log("CONTROL OK")

	www, skipped, err := run("0123456789")
	got := fileText(filepath.Join(www, "b", "index.html"))
	t.Logf("EXPECTED: later site and database restored, the file named, an error\nACTUAL: site %q, database %q, skipped %v, err %v", got, imported, skipped, err)
	if got != "b" || imported != "dump" {
		t.Error("PROBLEM CONFIRMED: everything after the oversized file is missing")
	}
	if err == nil || !strings.Contains(err.Error(), "sites/a/video.mp4") || !strings.Contains(err.Error(), "max_file_size") {
		t.Errorf("the error must name the file and the setting: %v", err)
	}
	if fileText(filepath.Join(www, "a", "video.mp4")) != "live" {
		t.Error("the live file must stay as it was")
	}
}

// F73461: a symlinked file in domains_dir is a domain like any other for the
// loader, but was left out of the backup without a word.
func TestFullBackupHoldsSymlinkedDomainFiles(t *testing.T) {
	noDBDump(t)
	m, mp := testManager(t)
	dir := t.TempDir()
	cfg, dd := filepath.Join(dir, "uwas.yaml"), filepath.Join(dir, "domains.d")
	putFile(t, cfg, "domains_dir: domains.d\n")
	putFile(t, filepath.Join(dd, "plain.yaml"), "host: plain.example\n")
	repo := filepath.Join(t.TempDir(), "linked.yaml")
	putFile(t, repo, "host: linked.example\n")
	if err := os.Symlink(repo, filepath.Join(dd, "linked.yaml")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(dir, filepath.Join(dd, "dir.yaml")); err != nil {
		t.Skip(err)
	}
	m.SetPaths(cfg, "")
	m.SetDomainPaths(filepath.Join(dir, "www"), dd, nil)
	info, err := m.CreateBackup("mem")
	if err != nil {
		t.Fatal(err)
	}
	files := archiveFiles(t, mp.files[info.Name])
	if files["domains.d/plain.yaml"] != "host: plain.example\n" {
		t.Fatalf("control: %v", files)
	}
	t.Log("CONTROL OK")
	if got := files["domains.d/linked.yaml"]; got != "host: linked.example\n" {
		t.Errorf("EXPECTED: the linked domain file in the backup, or a warning\nACTUAL: %q, warnings %v\nPROBLEM CONFIRMED", got, info.Warnings)
	}
}

// F73462: what a backup left out was only in the log in three cases: a site
// backup without the site's config, skipped sparse files, and a database dump
// without routines and events.
func TestBackupNamesWhatItLeftOut(t *testing.T) {
	oldMin, oldBudget := sparseMinApparent, sparseApparentBudget
	t.Cleanup(func() { sparseMinApparent, sparseApparentBudget = oldMin, oldBudget })
	origAll := dumpAllDatabasesFunc
	t.Cleanup(func() { dumpAllDatabasesFunc = origAll })
	dumpAllDatabasesFunc = testDumpAllHook(func() ([]byte, error) { return []byte("dump"), nil })

	m, mp := testManager(t)
	m.SetKeepCount(1)
	dir := t.TempDir()
	cfg, root := filepath.Join(dir, "uwas.yaml"), filepath.Join(dir, "www", "a.example")
	putFile(t, cfg, "domains:\n  - host: a.example\n")
	putFile(t, filepath.Join(root, "index.html"), "x")
	m.SetPaths(cfg, "")
	m.SetDomainPaths(filepath.Join(dir, "www"), "", []string{root})
	full := func() *BackupInfo {
		t.Helper()
		info, err := m.CreateBackup("mem")
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	site := func(host string) *BackupInfo {
		t.Helper()
		info, err := m.CreateDomainBackup(host, root, "", "mem")
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	if w := append(full().Warnings, site("a.example").Warnings...); len(w) > 0 {
		t.Fatalf("control: %v", w)
	}
	t.Log("CONTROL OK")
	expect := func(what string, info *BackupInfo, want string) {
		t.Helper()
		if got := strings.Join(info.Warnings, "; "); !strings.Contains(got, want) {
			t.Errorf("%s: EXPECTED: a warning with %q\nACTUAL: %q\nPROBLEM CONFIRMED", what, want, got)
		}
	}
	expect("site without config", site("gone.example"), "gone.example")

	dumpAllDatabasesFunc = testDumpAllHook(func() ([]byte, error) {
		return []byte("dump"), &reducedDumpError{missing: "stored routines, events", cause: os.ErrPermission}
	})
	expect("reduced dump", full(), "stored routines")
	dumpAllDatabasesFunc = testDumpAllHook(func() ([]byte, error) { return []byte("dump"), nil })

	sparseMinApparent, sparseApparentBudget = 1<<20, 1<<20
	f, err := os.Create(filepath.Join(root, "hole.img"))
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Truncate(8 << 20)
	f.Close()
	expect("sparse, full", full(), "hole.img")
	expect("sparse, site", site("a.example"), "hole.img")

	// None of these may stop retention: a site could fill the disk that way.
	fulls := 0
	for name := range mp.files {
		if strings.HasPrefix(name, "uwas-backup-") {
			fulls++
		}
	}
	if fulls != 1 {
		t.Errorf("%d full backups kept, want 1", fulls)
	}
}

// F73463: an SFTP server without GNU find (BusyBox, BSD, macOS) gives names
// only. Its backups had no date, so an interval schedule still started over
// with every start of UWAS.
func TestSFTPNamesOnlyListingHasDates(t *testing.T) {
	storage := t.TempDir()
	at := time.Now().UTC().Add(-29 * 24 * time.Hour).Truncate(time.Second)
	stamp := at.Format("20060102-150405.000000000")
	for _, n := range []string{"uwas-backup-" + stamp + ".tar.gz", "uwas-domain-a-b.example-" + stamp + ".tar.gz", "other.tar.gz"} {
		putFile(t, filepath.Join(storage, "backups", n), "x")
	}
	host, port, cleanup := startTestSSHServerLsFallback(t, storage)
	defer cleanup()
	p := NewSFTPProvider(host, port, "testuser", "", "testpass", "/backups", true)
	items, err := p.List(t.Context())
	if err != nil || len(items) != 3 {
		t.Fatalf("control: %v, %v", items, err)
	}
	t.Log("CONTROL OK")
	for _, it := range items {
		want := at
		if it.Name == "other.tar.gz" {
			want = time.Time{}
		}
		if !it.Created.Equal(want) {
			t.Errorf("%s: EXPECTED: %v\nACTUAL: %v\nPROBLEM CONFIRMED", it.Name, want, it.Created)
		}
	}
	m := New(config.BackupConfig{Provider: "sftp"}, logger.New("error", "text"))
	m.providers["sftp"] = p
	t.Cleanup(m.Stop)
	m.ScheduleBackup(30 * 24 * time.Hour)
	if next, ok := waitNext(t, m, at.Add(30*24*time.Hour)); !ok {
		t.Errorf("EXPECTED: next backup in a day\nACTUAL: in %v\nPROBLEM CONFIRMED", time.Until(next).Round(time.Hour))
	}
}
