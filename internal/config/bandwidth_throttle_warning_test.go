package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73803: "throttle" was offered as an action but nothing slows a site down.
func TestThrottleActionIsReported(t *testing.T) {
	for action, warned := range map[string]bool{"block": false, "alert": false, "throttle": true} {
		p := filepath.Join(t.TempDir(), "uwas.yaml")
		yaml := "domains:\n  - host: a.test\n    type: static\n    root: /srv/a\n    ssl: {mode: \"off\"}\n    bandwidth: {enabled: true, monthly_limit: 1GB, action: " + action + "}\n"
		if err := os.WriteFile(p, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		w := strings.Join(cfg.Warnings, "\n")
		if got := strings.Contains(w, "a.test") && strings.Contains(w, "throttle"); got != warned || !warned && w != "" {
			t.Errorf("%s: warnings %q", action, w)
		}
	}
}
