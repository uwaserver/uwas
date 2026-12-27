package wordpress

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

type auditDeps struct {
	fakeDeps
	seen map[string]bool
}

func (d auditDeps) RecordAudit(_ *http.Request, action, _ string, _ bool) { d.seen[action] = true }

// F73259: the audit log is documented to track all admin actions; core and
// plugin updates, deleting a plugin, reinstalling and fixing permissions left
// no entry.
func TestSiteChangesAreAudited(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no wp, chmod or chown: the calls fail, which is audited too
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "wp-includes"), 0o755)
	os.WriteFile(filepath.Join(root, "wp-config.php"), []byte("<?php\nrequire_once ABSPATH . 'wp-settings.php';\n"), 0o600)
	os.WriteFile(filepath.Join(root, "wp-includes", "version.php"), []byte("<?php"), 0o644)
	d := auditDeps{fakeDeps{root: root}, map[string]bool{}}
	h := New(d)
	call := func(f http.HandlerFunc) {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.SetPathValue("domain", "a.test")
		r.SetPathValue("action", "delete")
		r.SetPathValue("plugin", "akismet")
		f(httptest.NewRecorder(), r)
	}
	h.deps.RecordAudit(nil, "control", "", true)
	if !d.seen["control"] {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	call(h.PluginAction)
	call(h.UpdatePlugins)
	call(h.FixPermissions)
	for _, a := range []string{"wordpress.plugin", "wordpress.update_plugins", "wordpress.fix_permissions"} {
		if !d.seen[a] {
			t.Errorf("EXPECTED: an entry for %s\nACTUAL: none\nPROBLEM CONFIRMED", a)
		}
	}
}
