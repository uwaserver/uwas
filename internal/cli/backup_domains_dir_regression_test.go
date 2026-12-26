package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F72790: `uwas backup` archived only <config dir>/domains.d. Domain files
// named by domains_dir or include were left out of an archive reported as
// created, so a restore came back without those sites.
func TestBackupRestoreKeepsReferencedDomainFiles(t *testing.T) {
	t.Setenv("F72790_DIR", "from-env")
	for name, tc := range map[string]struct{ dir, extra string }{
		"auto domains.d":   {"domains.d", ""},
		"domains_dir":      {"sites", "domains_dir: sites\n"},
		"domains_dir env":  {"from-env", "domains_dir: ${F72790_DIR}\n"},
		"domains_dir deep": {"a/b", "domains_dir: ./a/b/\n"},
		"include":          {"extra", "include: [\"extra/*.yaml\"]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			src, dst := t.TempDir(), t.TempDir()
			cfg := filepath.Join(src, "uwas.yaml")
			writeTree(t, map[string]string{
				cfg: "global:\n  log_level: info\n" + tc.extra,
				filepath.Join(src, tc.dir, "a.test.yaml"): "host: a.test\ntype: static\nroot: " + filepath.ToSlash(src) + "\nssl:\n  mode: \"off\"\n",
			})
			out := filepath.Join(t.TempDir(), "b.tgz")
			captureStdout(t, func() {
				if err := (&BackupCommand{}).Run([]string{"-c", cfg, "--output", out, "--certs", filepath.Join(src, "none")}); err != nil {
					t.Fatal(err)
				}
				if err := restoreBackup(out, dst, t.TempDir()); err != nil {
					t.Fatal(err)
				}
			})
			c, err := config.Load(filepath.Join(dst, "uwas.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if len(c.Domains) != 1 || c.Domains[0].Host != "a.test" {
				t.Errorf("restored config has %d domains, want a.test", len(c.Domains))
			}
		})
	}
}

// Files outside the config directory cannot be restored to their own path;
// they are kept under external/ instead of being left out.
func TestBackupKeepsDomainFilesOutsideConfigDir(t *testing.T) {
	src, ext, dst := t.TempDir(), t.TempDir(), t.TempDir()
	cfg := filepath.Join(src, "uwas.yaml")
	writeTree(t, map[string]string{
		cfg:                              "domains_dir: " + filepath.ToSlash(ext) + "\n",
		filepath.Join(ext, "a.yaml"):     "host: a.test\n",
		filepath.Join(ext, "notes.text"): "not a domain file",
	})
	out := filepath.Join(t.TempDir(), "b.tgz")
	captureStdout(t, func() {
		if n, err := createBackupCount(out, cfg, filepath.Join(src, "none")); err != nil || n != 2 {
			t.Errorf("backup: %d files, err=%v; want 2, nil", n, err)
		}
		if err := restoreBackup(out, dst, t.TempDir()); err != nil {
			t.Error(err)
		}
	})
	abs := filepath.Join(ext, "a.yaml")
	got, err := os.ReadFile(filepath.Join(dst, "external", abs[len(filepath.VolumeName(abs)):]))
	if err != nil || string(got) != "host: a.test\n" {
		t.Errorf("external domain file = %q, %v", got, err)
	}
}

func writeTree(t *testing.T, files map[string]string) {
	t.Helper()
	for p, body := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A relative -c (the ./uwas.yaml that findConfig returns) and an absolute
// domains_dir name the same directory: stored once, at its place.
func TestBackupRelativeConfigAbsoluteDomainsDir(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	dir := filepath.Join(src, "domains.d")
	writeTree(t, map[string]string{
		filepath.Join(src, "uwas.yaml"): "domains_dir: " + filepath.ToSlash(dir) + "\n",
		filepath.Join(dir, "a.yaml"):    "host: a.test\n",
	})
	t.Chdir(src)
	out := filepath.Join(t.TempDir(), "b.tgz")
	if n, err := createBackupCount(out, "uwas.yaml", "none"); err != nil || n != 2 {
		t.Fatalf("backup: %d files, err=%v; want 2, nil", n, err)
	}
	captureStdout(t, func() {
		if err := restoreBackup(out, dst, t.TempDir()); err != nil {
			t.Error(err)
		}
	})
	if _, err := os.Stat(filepath.Join(dst, "domains.d", "a.yaml")); err != nil {
		t.Error(err)
	}
}
