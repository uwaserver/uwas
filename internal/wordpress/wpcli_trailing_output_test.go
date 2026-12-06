package wordpress

import (
	"encoding/json"
	"strings"
	"testing"
)

// #129: plugins print log lines to stdout under WP-CLI after the command's
// own output; JSON parsing and the PHP version must ignore them.
func TestExtractJSONDropsTrailingPluginOutput(t *testing.T) {
	noise := "PHP: 2026-11-07 17:26:23 [notice X 0][/var/www/x/wp-content/plugins/elementor/a.php::410] deprecated [array (\n  'trace' => [x]\n)]"
	in := "Deprecated: something\n" + `[{"ID":1,"user_login":"admin","roles":"administrator"}]` + noise
	var v []map[string]any
	if err := json.Unmarshal([]byte(extractJSON(in)), &v); err != nil || len(v) != 1 {
		t.Fatalf("parse after extractJSON: %v (%v)", err, v)
	}
	if got := extractJSON("no json here"); got != "no json here" {
		t.Fatalf("extractJSON(no json) = %q", got)
	}
}

func TestPHPVersionIgnoresPluginOutput(t *testing.T) {
	for in, want := range map[string]string{
		"8.4.27PHP: 2026-11-07 [notice] Elementor ...": "8.4.27",
		"Deprecated: x\n8.5.0RC1\n":                    "8.5.0RC1",
		"8.3.6":                                        "8.3.6",
	} {
		if got := strings.TrimSpace(phpVersionRE.FindString(in)); got != want {
			t.Errorf("version from %q = %q, want %q", in, got, want)
		}
	}
}
