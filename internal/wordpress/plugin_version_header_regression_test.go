package wordpress

import "testing"

// F73186: without WP-CLI a plugin's version was only found on a "* Version:"
// line. WordPress takes the header in any comment style; Akismet, shipped with
// WordPress, writes it without a star.
func TestPluginVersionInEveryHeaderStyle(t *testing.T) {
	if got := parsePluginVersion("<?php\n/**\n * Plugin Name: X\n * Version: 1.2\n */"); got != "1.2" {
		t.Fatalf("control: %q", got)
	}
	t.Log("CONTROL OK")
	for in, want := range map[string]string{
		"<?php\n/*\nPlugin Name: Akismet\nVersion: 5.3.1\nAuthor: A\n*/": "5.3.1",
		"<?php\r\n/*\r\nVersion: 5.3.1\r\n*/":                            "5.3.1",
		"<?php\n// Plugin Name: X\n// Version: 2.0\n":                    "2.0",
		"<?php /* Plugin Name: X */\n# version: 3.0\n":                   "3.0",
		"<?php\n/* Version: 4.1 */":                                      "4.1",
		"<?php\n/*\n * Requires PHP Version: 7.4\n * Version: 9\n */":    "9",
		"<?php\n$x = 'Version: 1';":                                      "",
	} {
		if got := parsePluginVersion(in); got != want {
			t.Errorf("%q\nEXPECTED: %q\nACTUAL: %q\nPROBLEM CONFIRMED", in, want, got)
		}
	}
}
