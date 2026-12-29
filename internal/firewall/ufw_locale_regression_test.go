package firewall

import (
	"os"
	"path/filepath"
	"testing"
)

// F73591: ufw translates its output and UWAS passed the system locale on, so
// with LANG=tr_TR.UTF-8 an active firewall was reported as inactive.
func TestStatusReadsUFWUnderTranslatedLocale(t *testing.T) {
	// Picks the language like gettext: LANGUAGE, LC_ALL, LC_MESSAGES, LANG.
	const script = `#!/bin/sh
l=${LANGUAGE:-${LC_ALL:-${LC_MESSAGES:-$LANG}}}
case "$l" in tr*) s="Durum: etkin";; *) s="Status: active";; esac
printf '%s\n\n     To   Action   From\n[ 1] 22/tcp                     ALLOW IN    Anywhere\n' "$s"
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ufw"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	for _, env := range [][2]string{{"C.UTF-8", ""}, {"tr_TR.UTF-8", ""}, {"tr_TR.UTF-8", "tr"}} {
		t.Setenv("LANG", env[0])
		t.Setenv("LANGUAGE", env[1])
		if st := GetStatus(); !st.Active || len(st.Rules) != 1 {
			t.Errorf("PROBLEM CONFIRMED: LANG=%s LANGUAGE=%s: active firewall reported as %+v", env[0], env[1], st)
		}
	}
}
