package wordpress

import (
	"os"
	"path/filepath"
	"testing"
)

// F73299: the prefix was read only in single quotes; anything else showed as
// "Prefix: " with a green badge, or as the default "wp_".
func TestSecurityStatusTablePrefixForms(t *testing.T) {
	snap := saveHooks()
	defer restoreHooks(snap)
	execCommandFn = fakeCmdFail("no wp-cli")
	for line, want := range map[string]string{
		"$table_prefix = 'abc_';":                                 "abc_", // control
		`$table_prefix = "xyz_";`:                                 "xyz_",
		"// $table_prefix = 'old_';\n$table_prefix  = 'new_';":    "new_",
		"$table_prefix = 'first_';\n$table_prefix = \"second_\";": "second_",
	} {
		root := seedWPConfig(t, "<?php\n"+line+"\n"+wpSettingsLine)
		if got := GetSecurityStatus(root).TablePrefix; got != want {
			t.Errorf("%s\nEXPECTED: %q\nACTUAL: %q\nPROBLEM CONFIRMED", line, want, got)
		}
	}
}

// F73300: the last Options line decides. "Block directory listing" put its line
// first and reported success while a later one kept the listing on.
func TestBlockDirListingWinsOverLaterOptions(t *testing.T) {
	snap := saveHooks()
	defer restoreHooks(snap)
	execCommandFn = fakeCmdFail("no wp-cli")
	yes := true
	for _, c := range []struct {
		name, have string
		blocked    bool // before
		want       string
	}{
		{"control: empty", "", false, "Options -Indexes\n\n"},
		{"control: already blocked", "Options -Indexes\n", true, "Options -Indexes\n"},
		{"later plus", "RewriteEngine On\nOptions +Indexes\n", false, "Options -Indexes\n\nRewriteEngine On\n"},
		{"overridden", "Options -Indexes\nOptions Indexes FollowSymLinks\n", false, "Options -Indexes\nOptions FollowSymLinks\n"},
		{"absolute without it", "Options FollowSymLinks\n", true, "Options FollowSymLinks\n"},
		{"comment", "# Options +Indexes\n", false, "Options -Indexes\n\n# Options +Indexes\n"},
	} {
		root := seedWPConfig(t, "<?php"+wpSettingsLine)
		ht := filepath.Join(root, ".htaccess")
		if err := os.WriteFile(ht, []byte(c.have), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := GetSecurityStatus(root).DirectoryListing; got != c.blocked {
			t.Errorf("%s: EXPECTED: blocked=%v\nACTUAL: %v\nPROBLEM CONFIRMED", c.name, c.blocked, got)
		}
		if _, err := Harden(root, HardenOptions{BlockDirListing: &yes}); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(ht)
		if string(got) != c.want || !GetSecurityStatus(root).DirectoryListing {
			t.Errorf("%s: EXPECTED: %q\nACTUAL: %q\nPROBLEM CONFIRMED", c.name, c.want, got)
		}
	}
}
