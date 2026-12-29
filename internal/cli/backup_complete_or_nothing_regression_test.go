package cli

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func backupSource(t *testing.T) (dir, cfg, certs string) {
	t.Helper()
	dir = t.TempDir()
	cfg, certs = filepath.Join(dir, "uwas.yaml"), filepath.Join(dir, "certs")
	if err := os.WriteFile(cfg, []byte("global:\n  log_level: info\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(certs, "a.test"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certs, "a.test", "key.pem"), []byte("KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, cfg, certs
}

// F73710: a backup that failed left a partial archive at --output, in place of
// the good one an earlier run had written there.
func TestFailedBackupKeepsTheEarlierArchive(t *testing.T) {
	dir, cfg, certs := backupSource(t)
	outDir := filepath.Join(dir, "out")
	if err := os.Mkdir(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(outDir, "b.tar.gz")
	run := func(cfg, certs, out string) error {
		return (&BackupCommand{}).Run([]string{"-c", cfg, "--certs", certs, "--output", out})
	}
	names := func() (s []string) {
		entries, _ := os.ReadDir(outDir)
		for _, e := range entries {
			s = append(s, e.Name())
		}
		return s
	}
	if err := run(cfg, certs, out); err != nil {
		t.Fatalf("control: %v", err)
	}
	good, err := os.ReadFile(out)
	if err != nil || len(names()) != 1 {
		t.Fatalf("control: %v, files %v", err, names())
	}
	// A directory in place of the config file cannot be added; nothing at all
	// to back up is a failure as well.
	for name, c := range map[string][2]string{"config unreadable": {certs, certs}, "nothing found": {dir + "/no.yaml", dir + "/none"}} {
		if err := run(c[0], c[1], out); err == nil {
			t.Fatalf("%s: no error", name)
		}
		if now, _ := os.ReadFile(out); string(now) != string(good) {
			t.Errorf("%s: the earlier archive is gone (%d bytes, had %d)", name, len(now), len(good))
		}
		if err := run(c[0], c[1], filepath.Join(outDir, "new.tar.gz")); err == nil {
			t.Fatalf("%s: no error", name)
		}
		if n := names(); len(n) != 1 {
			t.Errorf("%s: left behind: %v", name, n)
		}
	}
}

// F73711: certificates in a directory this user may not read were left out of
// the archive without a word.
func TestBackupNamesUnreadableCertificates(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir, cfg, certs := backupSource(t)
	run := func() string {
		return captureStderr(t, func() {
			if _, err := createBackupCount(filepath.Join(dir, "b.tar.gz"), cfg, certs); err != nil {
				t.Error(err)
			}
		})
	}
	if msg := run(); msg != "" {
		t.Fatalf("control: %q", msg)
	}
	for _, locked := range []string{filepath.Join(certs, "a.test"), certs} {
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		msg := run()
		os.Chmod(locked, 0o700)
		if !strings.Contains(msg, locked) {
			t.Errorf("%s unreadable: %q", locked, msg)
		}
	}
}

// F73712: `uwas restore` of an archive made in the dashboard dropped the domain
// files, the sites and the databases and said "Restore complete".
func TestRestoreOfADashboardArchive(t *testing.T) {
	run := func(mainCfg string, entries ...string) (string, string) {
		dir := t.TempDir()
		in, dst := filepath.Join(dir, "b.tar.gz"), filepath.Join(dir, "etc")
		f, err := os.Create(in)
		if err != nil {
			t.Fatal(err)
		}
		gw := gzip.NewWriter(f)
		tw := tar.NewWriter(gw)
		for _, name := range append([]string{"config/uwas.yaml"}, entries...) {
			body := "host: a.test\n"
			if name == "config/uwas.yaml" {
				body = mainCfg
			}
			tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0o600, Typeflag: tar.TypeReg})
			tw.Write([]byte(body))
		}
		tw.Close()
		gw.Close()
		f.Close()
		msg := captureStderr(t, func() {
			if err := restoreBackup(in, dst, filepath.Join(dir, "certs")); err != nil {
				t.Error(err)
			}
		})
		return dst, msg
	}
	const cfg = "global:\n  log_level: info\n"
	if _, msg := run(cfg, "config/domains.d/a.test.yaml"); msg != "" {
		t.Fatalf("control: %q", msg)
	}
	dst, msg := run(cfg, "domains.d/a.test.yaml", "sites/a.test/public_html/index.html", "databases/native-all-databases.sql")
	if b, err := os.ReadFile(filepath.Join(dst, "domains.d", "a.test.yaml")); err != nil || string(b) != "host: a.test\n" {
		t.Errorf("domain file: %q, %v", b, err)
	}
	for _, want := range []string{"sites/ was NOT restored", "databases/ was NOT restored"} {
		if !strings.Contains(msg, want) {
			t.Errorf("no %q in %q", want, msg)
		}
	}
	if strings.Contains(msg, "domains.d") {
		t.Errorf("domain files are where the config loads them: %q", msg)
	}
	if _, msg := run(cfg+"domains_dir: /srv/sites.d\n", "domains.d/a.test.yaml"); !strings.Contains(msg, "/srv/sites.d") {
		t.Errorf("another domains_dir is not named: %q", msg)
	}
}
