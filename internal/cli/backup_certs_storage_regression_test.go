package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73039: `uwas backup` read certificates only from /var/lib/uwas/certs. With
// global.acme.storage elsewhere (the first-run setup keeps them in
// ~/.uwas/certs) the archive had no certificate and no ACME account key, and
// the command still reported success.
func TestBackupFindsConfiguredCertStorage(t *testing.T) {
	t.Setenv("F73039_DIR", "env-certs")
	run := func(t *testing.T, storage, dir string, flags ...string) (certs map[string]string, restoreMsg string) {
		t.Helper()
		src, dstCfg, dstCerts := t.TempDir(), t.TempDir(), t.TempDir()
		storage = strings.ReplaceAll(storage, "SRC", filepath.ToSlash(src))
		cfg := filepath.Join(src, "uwas.yaml")
		writeTree(t, map[string]string{
			cfg:                                    "global:\n  acme:\n    storage: " + storage + "\n",
			filepath.Join(src, dir, "account.key"): "ACCOUNT",
			filepath.Join(src, dir, "a.test/key.pem"): "KEY",
		})
		out := filepath.Join(t.TempDir(), "b.tgz")
		args := append([]string{"-c", cfg, "--output", out}, flags...)
		for i, a := range args {
			args[i] = strings.ReplaceAll(a, "SRC", src)
		}
		captureStdout(t, func() {
			if err := (&BackupCommand{}).Run(args); err != nil {
				t.Fatal(err)
			}
		})
		restoreMsg = captureStderr(t, func() {
			captureStdout(t, func() {
				if err := (&RestoreCommand{}).Run([]string{"--input", out, "--config-dir", dstCfg, "--certs-dir", dstCerts}); err != nil {
					t.Fatal(err)
				}
			})
		})
		certs = map[string]string{}
		for _, name := range []string{"account.key", "a.test/key.pem"} {
			if b, err := os.ReadFile(filepath.Join(dstCerts, name)); err == nil {
				certs[name] = string(b)
			}
		}
		return certs, restoreMsg
	}

	if got, _ := run(t, "SRC/keep", "keep", "--certs", "SRC/keep"); got["account.key"] != "ACCOUNT" {
		t.Fatalf("control: explicit --certs archived %v", got)
	}
	t.Log("CONTROL OK")
	for name, tc := range map[string][2]string{
		"absolute":                {"SRC/certs", "certs"},
		"relative to the config":  {"certs", "certs"},
		"environment placeholder": {"SRC/${F73039_DIR}", "env-certs"},
	} {
		t.Run(name, func(t *testing.T) {
			got, msg := run(t, tc[0], tc[1])
			if got["account.key"] != "ACCOUNT" || got["a.test/key.pem"] != "KEY" {
				t.Errorf("EXPECTED: certificates of %s in the archive\nACTUAL: %v\nPROBLEM CONFIRMED", tc[0], got)
			}
			// The restored config still names its own storage directory.
			if !strings.Contains(msg, "--certs-dir") {
				t.Errorf("restore into another directory than global.acme.storage says nothing: %q", msg)
			}
		})
	}
	// An explicit --certs still wins over the config.
	if got, _ := run(t, "SRC/certs", "other", "--certs", "SRC/other"); got["account.key"] != "ACCOUNT" {
		t.Errorf("explicit --certs ignored: %v", got)
	}
}
