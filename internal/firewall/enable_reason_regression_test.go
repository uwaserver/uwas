//go:build unix

package firewall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73322: a refused enable, disable or delete was reported as "exit status 1".
func TestUFWRefusalsGiveTheReason(t *testing.T) {
	dir := t.TempDir()
	stub := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, "ufw"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	acts := map[string]func() error{"enable": Enable, "disable": Disable, "delete": func() error { return DeleteRule(1) }}
	stub("exit 0\n")
	for name, fn := range acts {
		if err := fn(); err != nil {
			t.Fatalf("control: %s: %v", name, err)
		}
	}
	t.Log("CONTROL OK")
	stub("echo 'ERROR: problem running ufw-init'\nexit 1\n")
	for name, fn := range acts {
		if err := fn(); err == nil || !strings.Contains(err.Error(), "problem running ufw-init") {
			t.Errorf("EXPECTED: %s: ufw's reason\nACTUAL: %v\nPROBLEM CONFIRMED", name, err)
		}
	}
}
