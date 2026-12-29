package admin

import (
	"os"
	"strings"
	"testing"
)

// F73780: the switch reaches the panel, the configuration and the file.
func TestSettingsCarryBlockEmptyUserAgent(t *testing.T) {
	const key = "global.block_empty_user_agent"
	s := settingsTestServer(t)
	if got := settingsBody(t, s)[key]; got != false {
		t.Fatalf("default: %v, want false", got)
	}
	for _, on := range []bool{true, false} {
		if on {
			putSettings(t, s, `{"`+key+`":true}`)
		} else {
			putSettings(t, s, `{"`+key+`":false}`)
		}
		file, err := os.ReadFile(s.configPath)
		if err != nil {
			t.Fatal(err)
		}
		if got := settingsBody(t, s)[key]; got != on || strings.Contains(string(file), "block_empty_user_agent: true") != on {
			t.Errorf("saved %v: panel %v, file:\n%s", on, got, file)
		}
	}
}
