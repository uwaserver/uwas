package wordpress

import (
	"os"
	"path/filepath"
	"testing"
)

// F73257: "allow directory listing" removed one exact spelling. Any other one
// stayed in force while the answer said "allowed", and a commented-out line
// swallowed the directive below it.
func TestAllowDirListingRemovesEverySpelling(t *testing.T) {
	no := false
	for _, c := range []struct{ name, have, want string }{
		{"control", "Options -Indexes\n\nRewriteEngine On\n", "RewriteEngine On\n"},
		{"with other options", "Options -Indexes +FollowSymLinks\nRewriteEngine On\n", "Options +FollowSymLinks\nRewriteEngine On\n"},
		{"case and indent", "  options   -indexes\r\nRewriteEngine On\n", "RewriteEngine On\n"},
		{"no newline at end", "RewriteEngine On\nOptions -Indexes", "RewriteEngine On\n"},
		{"two lines", "Options -Indexes\nX On\nOptions -Indexes\n", "X On\n"},
		{"comment", "# Options -Indexes\nRewriteEngine On\n", "# Options -Indexes\nRewriteEngine On\n"},
		{"nothing to do", "RewriteEngine On\n", "RewriteEngine On\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := seedWPConfig(t, "<?php"+wpSettingsLine)
			ht := filepath.Join(root, ".htaccess")
			os.WriteFile(ht, []byte(c.have), 0o644)
			if _, err := Harden(root, HardenOptions{BlockDirListing: &no}); err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(ht)
			if string(got) != c.want || noIndexesRe.Match(got) {
				t.Errorf("EXPECTED: %q\nACTUAL: %q\nPROBLEM CONFIRMED", c.want, got)
			}
		})
	}
}
