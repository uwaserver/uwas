package wordpress

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// F72949: PHP keeps the first define of a constant, so a numeric or quoted
// WP_DEBUG left above the new one kept debug on after it was turned off.
func TestSetDebugModeReplacesNumericDefines(t *testing.T) {
	first := func(content, name string) string {
		m := regexp.MustCompile(`(?m)^\s*define\s*\(\s*['"]` + name + `['"]\s*,\s*(.*?)\s*\)\s*;`).FindStringSubmatch(content)
		if m == nil {
			return "unset"
		}
		return m[1]
	}
	for _, tt := range []struct {
		name, defs string
		enable     bool
		debug, log string
	}{
		{"1 off", "define('WP_DEBUG', 1);\n", false, "false", "unset"},
		{"quoted 1 off", "define( \"WP_DEBUG\", \"1\" );\ndefine('WP_DEBUG_LOG', 1);\n", false, "false", "unset"},
		{"0 on", "define('WP_DEBUG', 0);\ndefine('WP_DEBUG_LOG', '0');\n", true, "true", "true"},
		// A custom log path is the owner's choice and is kept as it was.
		{"custom log path kept", "define('WP_DEBUG', 1);\ndefine('WP_DEBUG_LOG', '/srv/private/wp.log');\n", false, "false", "'/srv/private/wp.log'"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "wp-config.php")
			if err := os.WriteFile(p, []byte("<?php\n"+tt.defs+"require_once ABSPATH . 'wp-settings.php';\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := SetDebugMode(dir, tt.enable); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(p)
			if d, l := first(string(b), "WP_DEBUG"), first(string(b), "WP_DEBUG_LOG"); d != tt.debug || l != tt.log {
				t.Fatalf("WP_DEBUG=%s WP_DEBUG_LOG=%s, want %s and %s\n%s", d, l, tt.debug, tt.log, b)
			}
		})
	}
}
