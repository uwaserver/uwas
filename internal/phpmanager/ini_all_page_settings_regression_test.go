package phpmanager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// F73379: the PHP Config page writes twelve settings, but only eight were read
// back: the other four looked unset after every reload.
func TestGetConfigReturnsEverySettingOfThePage(t *testing.T) {
	ini := filepath.Join(t.TempDir(), "php.ini")
	if err := os.WriteFile(ini, []byte("[PHP]\nmemory_limit = 128M\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(testLogger())
	m.installations = []PHPInstall{{Version: "8.4.19", ConfigFile: ini}, {Version: "8.3.1"}}
	read := func(version string) map[string]string {
		t.Helper()
		cfg, err := m.GetConfig(version)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(cfg)
		got := map[string]string{}
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	// Without a php.ini PHP's own defaults apply.
	defaults := map[string]string{"max_input_vars": "1000", "opcache.memory_consumption": "128", "session.gc_maxlifetime": "1440", "max_file_uploads": "20"}
	for key, want := range map[string]string{
		"memory_limit": "300M", "max_input_vars": "5000", "opcache.memory_consumption": "192",
		"session.gc_maxlifetime": "7200", "max_file_uploads": "50",
	} {
		if err := m.SetConfig("8.4.19", key, want); err != nil {
			t.Fatal(err)
		}
		if got := read("8.4.19")[key]; got != want {
			t.Errorf("PROBLEM CONFIRMED: %s: EXPECTED %q as saved ACTUAL %q", key, want, got)
		} else if key == "memory_limit" {
			t.Log("CONTROL OK")
		}
		if got := read("8.3.1")[key]; defaults[key] != "" && got != defaults[key] {
			t.Errorf("PROBLEM CONFIRMED: %s without php.ini: EXPECTED %q ACTUAL %q", key, defaults[key], got)
		}
	}
}
