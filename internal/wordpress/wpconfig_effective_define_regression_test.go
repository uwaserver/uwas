package wordpress

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const wpRequireLine = "require_once ABSPATH . 'wp-settings.php';\n"

func writeWPSite(t *testing.T, config, htaccess string) string {
	t.Helper()
	root := t.TempDir()
	for name, data := range map[string]string{"wp-config.php": config, ".htaccess": htaccess} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// F72993: PHP keeps the first define of a constant. A define of 0 was left in
// place above the hardening one, so the option was reported on and had no
// effect.
func TestHardenReplacesZeroDefines(t *testing.T) {
	on := true
	for _, old := range []string{"false" /* control */, "0", "'0'", `"0"`} {
		root := writeWPSite(t, "<?php\ndefine('DISALLOW_FILE_EDIT', "+old+");\n"+wpRequireLine, "")
		if _, err := Harden(root, HardenOptions{DisableFileEdit: &on}); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(filepath.Join(root, "wp-config.php"))
		if n := strings.Count(string(data), "DISALLOW_FILE_EDIT"); n != 1 {
			t.Errorf("old value %s: EXPECTED: one define, true  ACTUAL: %d defines, PHP uses the first:\n%s", old, n, data)
		}
	}
}

// F72994: the site list and security panel looked for text in wp-config.php and
// .htaccess, not for the setting in effect.
func TestSiteStatusReadsEffectiveSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		config                string
		debug, ssl, editorOff bool
	}{
		"control on":     {"define('WP_DEBUG', true);\ndefine('FORCE_SSL_ADMIN', true);\ndefine('DISALLOW_FILE_EDIT', true);\n", true, true, true},
		"control none":   {"", false, false, false},
		"set to false":   {"define('WP_DEBUG', false);\ndefine('FORCE_SSL_ADMIN', false);\ndefine('DISALLOW_FILE_EDIT', false);\n", false, false, false},
		"commented out":  {"// define('WP_DEBUG', true);\n# define('FORCE_SSL_ADMIN', true);\n/*\ndefine('DISALLOW_FILE_EDIT', true);\n*/\n", false, false, false},
		"numeric":        {"define(\"WP_DEBUG\", 1);\ndefine('FORCE_SSL_ADMIN', '1');\ndefine('DISALLOW_FILE_EDIT', 1);\n", true, true, true},
		"first one wins": {"define('WP_DEBUG', false);\ndefine('WP_DEBUG', true);\n", false, false, false},
		"salt with /*":   {"define('AUTH_KEY', 'a/*b');\ndefine('WP_DEBUG', true);\n/**#@-*/\n", true, false, false},
		"salt with //":   {"define('AUTH_KEY', 'a//b#c'); define('WP_DEBUG', true);\n", true, false, false},
	} {
		root := writeWPSite(t, "<?php\n"+tc.config+wpRequireLine, "")
		h := checkWPHealth(filepath.Join(root, "wp-config.php"), root)
		if h.Debug != tc.debug || h.SSL != tc.ssl || h.FileEdit != tc.editorOff {
			t.Errorf("list, %s: EXPECTED: debug=%v ssl=%v file_edit=%v  ACTUAL: %v %v %v", name, tc.debug, tc.ssl, tc.editorOff, h.Debug, h.SSL, h.FileEdit)
		}
		st := GetSecurityStatus(root)
		if st.DebugEnabled != tc.debug || st.SSLForced != tc.ssl || st.FileEditDisabled != tc.editorOff {
			t.Errorf("panel, %s: EXPECTED: debug=%v ssl=%v file_edit=%v  ACTUAL: %v %v %v", name, tc.debug, tc.ssl, tc.editorOff, st.DebugEnabled, st.SSLForced, st.FileEditDisabled)
		}
	}

	root := writeWPSite(t, "<?php\ndefine('DB_NAME', 'live');\n// define('DB_NAME', 'old');\n", "")
	if db, _, _ := parseWPConfig(filepath.Join(root, "wp-config.php")); db != "live" {
		t.Errorf("database: EXPECTED: live  ACTUAL: %s", db)
	}
	root = writeWPSite(t, "<?php\n// define('WP_HOME', 'https://old.example');\ndefine('WP_HOME', 'https://live.example');\n", "")
	if u := detectSiteURL(root); u != "https://live.example" {
		t.Errorf("site URL: EXPECTED: https://live.example  ACTUAL: %s", u)
	}
}

// A commented-out "-Indexes" was reported as active, and Harden then skipped
// the write it was asked for (F72994).
func TestCommentedIndexesOptionIsNotActive(t *testing.T) {
	on := true
	for _, tc := range []struct {
		ht     string
		active bool
	}{
		{"Options -Indexes\n", true}, // controls
		{"  options +FollowSymLinks -Indexes\n", true},
		{"# Options -Indexes\n", false},
	} {
		root := writeWPSite(t, "<?php\n"+wpRequireLine, tc.ht)
		if got := GetSecurityStatus(root).DirectoryListing; got != tc.active {
			t.Errorf("%q: EXPECTED: blocked=%v  ACTUAL: %v", tc.ht, tc.active, got)
		}
		if _, err := Harden(root, HardenOptions{BlockDirListing: &on}); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(filepath.Join(root, ".htaccess"))
		if want := map[bool]string{true: tc.ht, false: "Options -Indexes\n\n" + tc.ht}[tc.active]; string(data) != want {
			t.Errorf("%q after Harden: EXPECTED: %q  ACTUAL: %q", tc.ht, want, data)
		}
	}
}
