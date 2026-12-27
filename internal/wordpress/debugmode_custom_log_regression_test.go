package wordpress

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73077: a custom WP_DEBUG_LOG path is kept, but turning debug on added a second
// define for it. PHP keeps the first and warns "Constant already defined" on
// every request, before WordPress has sent its headers.
func TestSetDebugModeDoesNotRedefineCustomLog(t *testing.T) {
	enable := func(defs string) string {
		dir := t.TempDir()
		p := filepath.Join(dir, "wp-config.php")
		if err := os.WriteFile(p, []byte("<?php\n"+defs+"require_once ABSPATH . 'wp-settings.php';\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Twice: the toggle must stay stable.
		for i := 0; i < 2; i++ {
			if err := SetDebugMode(dir, true); err != nil {
				t.Fatal(err)
			}
		}
		b, _ := os.ReadFile(p)
		return stripPHPComments(string(b))
	}
	for _, defs := range []string{"", "define('WP_DEBUG_LOG', false);\n", "/*\ndefine('WP_DEBUG_LOG', '/old.log');\n*/\n"} {
		if got := enable(defs); strings.Count(got, "define('WP_DEBUG_LOG', true)") != 1 {
			t.Fatalf("control %q:\n%s", defs, got)
		}
	}
	t.Log("CONTROL OK")
	for _, def := range []string{
		"define('WP_DEBUG_LOG', '/srv/private/wp.log');\n",
		"define( \"WP_DEBUG_LOG\", __DIR__ . '/../wp.log' );\n",
	} {
		got := enable(def)
		n := strings.Count(got, "WP_DEBUG_LOG")
		t.Logf("EXPECTED: 1 WP_DEBUG_LOG define\nACTUAL: %d", n)
		if n != 1 || !strings.Contains(got, strings.TrimSpace(def)) || !strings.Contains(got, "define('WP_DEBUG', true)") {
			t.Fatalf("PROBLEM CONFIRMED: WP_DEBUG_LOG defined twice:\n%s", got)
		}
	}
}
