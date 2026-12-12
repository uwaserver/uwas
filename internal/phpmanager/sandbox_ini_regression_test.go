package phpmanager

import (
	"os"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
)

// F72707: buildDomainINIFor must still generate the sandboxed per-domain php.ini
// when a tracked domain has no config overrides and the PHP installation has an
// empty ConfigFile.
func TestBuildDomainINIEnforcesSandboxWhenConfigFileEmpty(t *testing.T) {
	m := New(logger.New("error", "text"))
	inst := PHPInstall{Version: "8.4.19", Binary: "/usr/bin/php-cgi", SAPI: "cgi-fcgi", ConfigFile: ""}
	m.SetInstallationsForTesting([]PHPInstall{inst})

	webRoot := t.TempDir()
	if _, err := m.AssignDomainWithRoot("tenant.test", "8.4", webRoot); err != nil {
		t.Fatalf("AssignDomainWithRoot: %v", err)
	}

	iniPath, err := m.buildDomainINIFor("tenant.test", inst, nil, false)
	if err != nil {
		t.Fatalf("buildDomainINIFor: %v", err)
	}
	if iniPath == "" {
		t.Fatal("buildDomainINIFor returned empty path for tracked domain with empty ConfigFile")
	}
	t.Cleanup(func() { os.Remove(iniPath) })

	data, err := os.ReadFile(iniPath)
	if err != nil {
		t.Fatalf("read generated INI: %v", err)
	}
	content := string(data)
	for _, want := range []string{"disable_functions", "allow_url_include = Off", "open_basedir"} {
		if !strings.Contains(content, want) {
			t.Errorf("generated INI missing %q:\n%s", want, content)
		}
	}

	// Control: untracked domain with empty ConfigFile and no overrides still returns "".
	if got, err := m.buildDomainINIFor("untracked.test", inst, nil, false); err != nil || got != "" {
		t.Errorf("untracked domain: got (%q, %v), want (\"\", nil)", got, err)
	}
}
