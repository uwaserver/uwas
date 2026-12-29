package wordpress

import (
	"os"
	"path/filepath"
	"testing"
)

// aboveRootSite lays out a WordPress whose wp-config.php is one directory above
// its web root, a layout wp-load.php supports, and returns the web root.
func aboveRootSite(t *testing.T, core bool) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "shop.example.com", "public_html")
	if err := os.MkdirAll(filepath.Join(root, "wp-includes"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(filepath.Dir(root), "wp-config.php"): "<?php\ndefine('DB_NAME', 'shopdb');\ndefine('WP_DEBUG', true);\ndefine('WP_HOME', 'https://www.shop.example.com');\n$table_prefix = 'sh_';\n",
	}
	if core {
		files[filepath.Join(root, "wp-load.php")] = "<?php\n"
		files[filepath.Join(root, "wp-includes", "version.php")] = "<?php\n$wp_version = '6.8.1';\n"
	}
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// F73762: a WordPress with its wp-config.php above the web root was not taken
// for one. It was missing from the WordPress page, and the installer's "already
// installed" check let a second install run over the live site.
func TestWordPressWithConfigAboveRootIsDetected(t *testing.T) {
	snap := saveHooks()
	defer restoreHooks(snap)
	execCommandFn = fakeCmdFail("")

	// Control: the usual layout, and a stray config above a root without WordPress.
	usual := aboveRootSite(t, true)
	if err := os.Rename(filepath.Join(filepath.Dir(usual), "wp-config.php"), filepath.Join(usual, "wp-config.php")); err != nil {
		t.Fatal(err)
	}
	if !IsWordPress(usual) || len(DetectSites([]DomainInfo{{Host: "a", WebRoot: usual}})) != 1 {
		t.Fatal("control: the usual layout is not detected")
	}
	if IsWordPress(aboveRootSite(t, false)) {
		t.Fatal("control: a web root without WordPress is taken for one")
	}
	t.Log("CONTROL OK")

	root := aboveRootSite(t, true)
	sites := DetectSites([]DomainInfo{{Host: "shop.example.com", WebRoot: root}})
	st := GetSecurityStatus(root)
	url := detectSiteURL(root)
	t.Logf("EXPECTED: detected, one site with database shopdb, prefix sh_, debug on, URL https://www.shop.example.com\nACTUAL: detected=%v sites=%d prefix=%q debug=%v url=%s",
		IsWordPress(root), len(sites), st.TablePrefix, st.DebugEnabled, url)
	if !IsWordPress(root) || len(sites) != 1 || sites[0].DBName != "shopdb" || !sites[0].Health.Debug ||
		st.TablePrefix != "sh_" || !st.DebugEnabled || url != "https://www.shop.example.com" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// Detecting such a site also lets the debug switch and Harden through. They
// write only a wp-config.php in the web root: here they must refuse, and leave
// nothing behind; a new file there would take the place of the real one.
func TestConfigAboveRootIsNotWritten(t *testing.T) {
	snap := saveHooks()
	defer restoreHooks(snap)
	execCommandFn = fakeCmdFail("")
	root := aboveRootSite(t, true)
	above := filepath.Join(filepath.Dir(root), "wp-config.php")
	before, err := os.ReadFile(above)
	if err != nil {
		t.Fatal(err)
	}
	on := true
	if err := SetDebugMode(root, false); err == nil {
		t.Error("SetDebugMode reported success")
	}
	if _, err := Harden(root, HardenOptions{DisableXMLRPC: &on, DisableFileEdit: &on, ForceSSLAdmin: &on, BlockDirListing: &on}); err == nil {
		t.Error("Harden reported success")
	}
	_, _ = FixPermissions(root)
	if after, err := os.ReadFile(above); err != nil || string(after) != string(before) {
		t.Errorf("the file above the web root changed: %q, %v", after, err)
	}
	for _, name := range []string{"wp-config.php", ".htaccess", "wp-content/mu-plugins/uwas-security.php"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Errorf("%s was created in the web root", name)
		}
	}
}
