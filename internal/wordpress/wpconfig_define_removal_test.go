package wordpress

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setWPConfigDefine must remove every existing form of a define that the
// status check counts as "on" (true, 1, '1', "1"), not only true/false: PHP
// keeps the FIRST define of a constant, so a leftover 1 above the inserted
// false wins and turning the option off does nothing.
func TestSetWPConfigDefineRemovesAllTruthyForms(t *testing.T) {
	forms := []string{
		"define('FORCE_SSL_ADMIN', true);",
		"define('FORCE_SSL_ADMIN', TRUE);",
		"define(\"FORCE_SSL_ADMIN\", 1);",
		"define('FORCE_SSL_ADMIN', '1');",
		"define('FORCE_SSL_ADMIN', \"1\");",
		"define('FORCE_SSL_ADMIN', false);",
	}
	for _, form := range forms {
		t.Run(form, func(t *testing.T) {
			dir := t.TempDir()
			cfg := "<?php\n" + form + "\nrequire_once ABSPATH . 'wp-settings.php';\n"
			if err := os.WriteFile(filepath.Join(dir, "wp-config.php"), []byte(cfg), 0o644); err != nil {
				t.Fatal(err)
			}
			off := false
			if _, err := Harden(dir, HardenOptions{ForceSSLAdmin: &off}); err != nil {
				t.Fatalf("Harden: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "wp-config.php"))
			if err != nil {
				t.Fatal(err)
			}
			got := string(data)
			if forceSSLAdminOn(got) {
				t.Errorf("FORCE_SSL_ADMIN still reads as ON after disabling:\n%s", got)
			}
			if !strings.Contains(got, "define('FORCE_SSL_ADMIN', false);") {
				t.Errorf("missing explicit false define:\n%s", got)
			}
			if n := strings.Count(got, "FORCE_SSL_ADMIN"); n != 1 {
				t.Errorf("expected exactly one FORCE_SSL_ADMIN define, found %d:\n%s", n, got)
			}
		})
	}
}

// Enabling must likewise leave exactly one define, and it must be the on one.
func TestSetWPConfigDefineEnableReplacesExisting(t *testing.T) {
	dir := t.TempDir()
	cfg := "<?php\ndefine('FORCE_SSL_ADMIN', false);\nrequire_once ABSPATH . 'wp-settings.php';\n"
	if err := os.WriteFile(filepath.Join(dir, "wp-config.php"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := Harden(dir, HardenOptions{ForceSSLAdmin: &on}); err != nil {
		t.Fatalf("Harden: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "wp-config.php"))
	got := string(data)
	if !forceSSLAdminOn(got) {
		t.Errorf("FORCE_SSL_ADMIN not on after enabling:\n%s", got)
	}
	if n := strings.Count(got, "FORCE_SSL_ADMIN"); n != 1 {
		t.Errorf("expected exactly one FORCE_SSL_ADMIN define, found %d:\n%s", n, got)
	}
}
