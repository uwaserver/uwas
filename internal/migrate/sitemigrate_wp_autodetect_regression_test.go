package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runMigrateWithConfig(t *testing.T, wpConfig string, req MigrateRequest) (*MigrateResult, *MigrateRequest) {
	t.Helper()
	oldSync, oldDB, oldChown := runSyncFiles, runMigrateDB, runChown
	t.Cleanup(func() { runSyncFiles, runMigrateDB, runChown = oldSync, oldDB, oldChown })
	var got *MigrateRequest
	runSyncFiles = func(r MigrateRequest, _ *strings.Builder) string {
		if wpConfig != "" {
			if err := os.WriteFile(filepath.Join(r.LocalRoot, "wp-config.php"), []byte(wpConfig), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return "ok"
	}
	runMigrateDB = func(r MigrateRequest, _ *strings.Builder) string { got = &r; return "ok" }
	runChown = func(string) error { return nil }
	req.SourceHost, req.SourcePath, req.Domain, req.LocalRoot = "old.test", "/var/www/x", "a.test", t.TempDir()
	return Migrate(req), got
}

// F73297: the page says an empty database form is filled from wp-config.php.
// Nothing did that: the site arrived without its database, reported as done.
func TestMigrateReadsDatabaseFromWPConfig(t *testing.T) {
	const cfg = "<?php\n// define('DB_NAME', 'old');\ndefine( 'DB_NAME', 'shop' );\ndefine(\"DB_USER\", \"shopu\");\ndefine('DB_PASSWORD', 'it\\'s\\\\1');\ndefine('DB_HOST', 'db.internal:3306');\nrequire_once ABSPATH . 'wp-settings.php';\n"
	_, got := runMigrateWithConfig(t, cfg, MigrateRequest{DBName: "typed", DBUser: "u", DBPass: "p"})
	if got == nil || got.DBName != "typed" || got.DBPass != "p" {
		t.Fatalf("control: typed values not used: %+v", got)
	}
	t.Log("CONTROL OK: typed values are used as they are")

	res, got := runMigrateWithConfig(t, cfg, MigrateRequest{DBHost: "localhost"}) // the page always sends this host
	if got == nil || got.DBName != "shop" || got.DBUser != "shopu" || got.DBPass != `it's\1` || got.DBHost != "db.internal" {
		t.Fatalf("EXPECTED: database shop of shopu on db.internal\nACTUAL: %+v\nPROBLEM CONFIRMED", got)
	}
	if res.DBImport != "ok" || res.Error != "" {
		t.Errorf("result: %+v", res)
	}

	// What cannot be read is said, not skipped in silence.
	for _, odd := range []string{
		"<?php\ndefine('DB_NAME', getenv('DB'));\n",
		"<?php\ndefine('DB_NAME', 'a');\ndefine('DB_USER', 'u');\ndefine('DB_PASSWORD', \"x$y\");\n",
		"<?php\ndefine('DB_NAME', 'a');\ndefine('DB_USER', 'u');\ndefine('DB_PASSWORD', 'p');\ndefine('DB_HOST', 'h:3307');\n",
	} {
		res, got := runMigrateWithConfig(t, odd, MigrateRequest{})
		if got != nil || res.Status != "done" || res.DBImport != "skipped" || !strings.Contains(res.Error, "wp-config.php") {
			t.Errorf("EXPECTED: skipped with a reason\nACTUAL: %+v / %+v", res, got)
		}
	}
	// Control: a site without WordPress has no database step and no error.
	if res, got := runMigrateWithConfig(t, "", MigrateRequest{}); got != nil || res.Error != "" || res.DBImport != "skipped" {
		t.Errorf("no wp-config.php: %+v / %+v", res, got)
	}
}
