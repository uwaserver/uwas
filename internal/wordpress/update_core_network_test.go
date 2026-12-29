package wordpress

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// F73430: `wp core update-db` upgrades one site only. On a multisite network
// the other sites kept the old database version; --network covers them all,
// but wp-cli refuses that flag on a single-site install.
func TestF73430UpdateCoreUpdatesEveryNetworkSite(t *testing.T) {
	for _, c := range []struct {
		name, config string
		network      bool
		file         string // where wp-config.php is, "" for the web root
	}{
		{"multisite", "<?php\ndefine( 'WP_ALLOW_MULTISITE', true );\ndefine( 'MULTISITE', true );\n", true, ""},
		{"control: single site", "<?php\ndefine( 'DB_NAME', 'x' );\n", false, ""},
		{"control: network allowed but not set up", "<?php\ndefine( 'WP_ALLOW_MULTISITE', true );\n", false, ""},
		{"control: switched off in a comment", "<?php\n// define( 'MULTISITE', true );\n", false, ""},
		{"control: no wp-config.php here", "", false, ""},
		// F73559: WordPress also reads it from the directory above.
		{"multisite, wp-config.php above the web root", "<?php\ndefine( 'MULTISITE', true );\n", true, "../wp-config.php"},
	} {
		t.Run(c.name, func(t *testing.T) {
			snap := saveHooks()
			defer restoreHooks(snap)
			execLookPathFn = fakeLookPathOK
			root := filepath.Join(t.TempDir(), "public_html")
			if err := os.Mkdir(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if c.config != "" {
				if err := os.WriteFile(filepath.Join(root, cmp.Or(c.file, "wp-config.php")), []byte(c.config), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ranDB, network := false, false
			execCommandFn = func(_ string, args ...string) *exec.Cmd {
				if slices.Contains(args, "update-db") {
					ranDB, network = true, slices.Contains(args, "--network")
				}
				return exec.Command("echo", "Success")
			}
			if _, err := UpdateCore(root); err != nil {
				t.Fatal(err)
			}
			if !ranDB || network != c.network {
				t.Errorf("update-db ran = %v with --network = %v, want --network = %v", ranDB, network, c.network)
			}
		})
	}
}
