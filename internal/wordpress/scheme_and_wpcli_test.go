package wordpress

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// The links of a site pointed to https even with SSL off, where nothing answers.
func TestSiteLinksFollowSSLMode(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "wp-config.php"), []byte("<?php\ndefine('DB_NAME', 'x');\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sites := DetectSites([]DomainInfo{
		{Host: "tls.example.com", WebRoot: root},
		{Host: "plain.example.com", WebRoot: root, PlainHTTP: true},
	})
	if len(sites) != 2 {
		t.Fatalf("sites = %d, want 2", len(sites))
	}
	if got := sites[0].AdminURL; got != "https://tls.example.com/wp-admin/" {
		t.Errorf("AdminURL with SSL = %q", got)
	}
	if got := sites[1].AdminURL; got != "http://plain.example.com/wp-admin/" {
		t.Errorf("AdminURL without SSL = %q", got)
	}
	if got := sites[1].SiteURL; got != "http://plain.example.com" {
		t.Errorf("SiteURL without SSL = %q", got)
	}
}

func TestMissingWPCLIIsNamed(t *testing.T) {
	origExec, origID := execCommandFn, wpRunIdentityFn
	t.Cleanup(func() { execCommandFn, wpRunIdentityFn = origExec, origID })
	wpRunIdentityFn = func(string) (*runIdentity, error) { return nil, nil }
	execCommandFn = func(string, ...string) *exec.Cmd { return exec.Command("uwas-test-no-such-wp") }
	if _, err := ListUsers(t.TempDir()); !errors.Is(err, errWPCLIMissing) {
		t.Fatalf("err = %v, want errWPCLIMissing", err)
	}
}

// What wp-cli prints for a site UWAS installed: its must-use plugin has
// "update": false, and the whole list was dropped for a folder scan that knows
// no status, so an active plugin still offered "Activate".
func TestPluginListWithMustUsePlugin(t *testing.T) {
	origExec, origID := execCommandFn, wpRunIdentityFn
	t.Cleanup(func() { execCommandFn, wpRunIdentityFn = origExec, origID })
	wpRunIdentityFn = func(string) (*runIdentity, error) { return nil, nil }
	var out string
	execCommandFn = func(string, ...string) *exec.Cmd { return exec.Command("printf", "%s", out) }

	out = `[{"name":"akismet","status":"active","update":"available","version":"5.7.1","update_version":"5.7.2"},` +
		`{"name":"hello","status":"inactive","update":"none","version":"1.7.2","update_version":""},` +
		`{"name":"uwas-rewrite","status":"must-use","update":false,"version":"","update_version":""}]`
	plugins := listPlugins(t.TempDir())
	want := []PluginInfo{
		{Name: "akismet", Version: "5.7.1", Status: "active", Update: "5.7.2"},
		{Name: "hello", Version: "1.7.2", Status: "inactive"},
		{Name: "uwas-rewrite", Status: "must-use"},
	}
	if !slices.Equal(plugins, want) {
		t.Fatalf("plugins = %+v\nwant %+v", plugins, want)
	}
	if n := countUpdates(plugins); n != 1 {
		t.Errorf("plugin updates = %d, want 1", n)
	}

	out = `[{"name":"twentytwentyfive","status":"inactive","update":"version higher than expected","version":"1.6","update_version":""}]`
	if n := countUpdates2(listThemes(t.TempDir())); n != 0 {
		t.Errorf("theme updates = %d, want 0", n)
	}
}
