package siteuser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F72764: ensureSFTPConfig must insert Subsystem sftp internal-sftp before any
// Match block rather than appending it inside a Match block at EOF.
func TestEnsureSFTPConfigPlacesSubsystemBeforeMatch(t *testing.T) {
	origPath := sshdConfigPath
	t.Cleanup(func() { sshdConfigPath = origPath })

	cfgFile := filepath.Join(t.TempDir(), "sshd_config")
	initial := "Port 22\nMatch Group admins\n    AllowTcpForwarding yes\n"
	if err := os.WriteFile(cfgFile, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	sshdConfigPath = cfgFile

	if err := ensureSFTPConfig("uwas-example--com", "/var/www/example.com", "/public_html"); err != nil {
		t.Fatalf("ensureSFTPConfig failed: %v", err)
	}
	out, err := os.ReadFile(cfgFile)
	if err != nil {
		t.Fatal(err)
	}
	content := string(out)
	subIdx := strings.Index(content, "Subsystem sftp internal-sftp")
	matchIdx := strings.Index(content, "Match Group admins")
	if subIdx < 0 || matchIdx < 0 || subIdx > matchIdx {
		t.Fatalf("Subsystem placed inside/after Match block:\n%s", content)
	}
}
