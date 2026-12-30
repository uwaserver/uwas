package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73847: `uwas backup` exited 0 when a certificate or domain file could not be
// added, so a cron job took an archive without the TLS keys for a good one.
func TestIncompleteBackupIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir, cfg, certs := backupSource(t)
	domain := filepath.Join(dir, "domains.d", "a.test.yaml")
	if err := os.MkdirAll(filepath.Dir(domain), 0o700); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(dir, ".env")
	for _, p := range []string{domain, env} {
		if err := os.WriteFile(p, []byte("host: a.test\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A link to nothing holds nothing that could be lost.
	if err := os.Symlink(filepath.Join(certs, "none"), filepath.Join(certs, "dangling.pem")); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "b.tar.gz")
	run := func(cfg string) (err error) {
		captureStderr(t, func() {
			err = (&BackupCommand{}).Run([]string{"-c", cfg, "--certs", certs, "--output", out})
		})
		return err
	}
	if err := run(cfg); err != nil {
		t.Fatalf("control: %v", err)
	}
	for _, locked := range []string{filepath.Join(certs, "a.test", "key.pem"), filepath.Join(certs, "a.test"), certs, domain, filepath.Dir(domain), env} {
		st, err := os.Stat(locked)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(out)
		os.Chmod(locked, 0)
		err = run(cfg)
		os.Chmod(locked, st.Mode())
		if err == nil || !strings.Contains(err.Error(), "incomplete") {
			t.Errorf("%s unreadable: err = %v, want an incomplete backup", locked, err)
		}
		// What could be read is kept.
		if m := f21802Members(t, out); m["config/uwas.yaml"] == "" {
			t.Errorf("%s unreadable: archive holds %v", locked, m)
		}
	}
	if err := run(filepath.Join(dir, "typo.yaml")); err == nil {
		t.Error("the configuration was not found: no error")
	}
}
