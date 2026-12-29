package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// F73725: saving the configuration replaced a ${VAR} in a duration or a size
// with its value whenever the normal form is spelt differently.
func TestSaveKeepsEnvReferencesOfDurationsAndSizes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "uwas.yaml")
	for value, keep := range map[string][2]bool{ // as duration, as size
		"30s": {true, false}, "5m": {true, false}, "90": {true, true}, "1.5h": {true, false},
		"512MB": {false, true}, "1024MB": {false, true}, "1048576": {false, true},
	} {
		t.Setenv("F73725_V", value)
		for i, field := range []string{"  timeouts:\n    read: ${F73725_V}\n", "  cache:\n    memory_limit: ${F73725_V}\n"} {
			if !keep[i] {
				continue
			}
			src := []byte("global:\n" + field)
			if err := os.WriteFile(path, src, 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("%s: %v", value, err)
			}
			written, err := yaml.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if out := string(PreserveEnvReferences(src, written)); !strings.Contains(out, "${F73725_V}") {
				t.Errorf("%s in %q: the reference is gone", value, field)
			}
			// A value the operator changed stays.
			cfg.Global.Timeouts.Read.Duration++
			cfg.Global.Cache.MemoryLimit++
			if written, err = yaml.Marshal(cfg); err != nil {
				t.Fatal(err)
			}
			if out := string(PreserveEnvReferences(src, written)); strings.Contains(out, "${") {
				t.Errorf("control %s in %q: the new value was dropped", value, field)
			}
		}
	}
}
