package phpmanager

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F72939: the generated per-domain php.ini is the base file followed by the
// UWAS sandbox and the domain's overrides. A base file ending in a [HOST=] or
// [PATH=] section scoped all of them to that host/path, so the site ran
// without open_basedir and disable_functions.
func TestDomainINISandboxIsGlobalAfterHostOrPathSection(t *testing.T) {
	for _, base := range []string{
		"[PHP]\nmemory_limit = 128M\n",
		"[PHP]\nmemory_limit = 128M\n\n[HOST=dev.example.test]\ndisplay_errors = On\n",
		"[path=/srv/www/dev]\ndisplay_errors = On",
	} {
		dir := t.TempDir()
		cfg := filepath.Join(dir, "php.ini")
		if err := os.WriteFile(cfg, []byte(base), 0o644); err != nil {
			t.Fatal(err)
		}
		m := New(testLogger())
		m.domainMap["tenant.test"] = &domainInstance{domain: "tenant.test", version: "8.4", webRoot: dir}
		p, err := m.buildDomainINI("tenant.test", PHPInstall{Version: "8.4.1", ConfigFile: cfg}, map[string]string{"memory_limit": "64M"})
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(p)
		os.Remove(p)
		if err != nil {
			t.Fatal(err)
		}
		global, special := map[string]string{}, false
		for _, l := range strings.Split(string(data), "\n") {
			l = strings.TrimSpace(l)
			if isSection, sp := iniSectionScope(l); isSection {
				special = sp
			} else if k, v, ok := strings.Cut(l, "="); ok && !special && l[0] != ';' {
				global[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		if !strings.Contains(global["disable_functions"], "shell_exec") || !strings.HasPrefix(global["open_basedir"], dir) {
			t.Errorf("base %q: sandbox is not global: disable_functions=%q open_basedir=%q", base, global["disable_functions"], global["open_basedir"])
		}
		if global["memory_limit"] != "64M" {
			t.Errorf("base %q: global memory_limit=%q, want the domain's 64M", base, global["memory_limit"])
		}
	}
}
