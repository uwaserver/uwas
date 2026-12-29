package migrate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// F73555: the clone of a WordPress multisite kept the source's name in
// DOMAIN_CURRENT_SITE and in the network's tables, so it sent every visitor and
// editor to the live site.
func TestCloneMovesMultisiteNetwork(t *testing.T) {
	origExec, origLook, origDB, origChown := execCommandFn, execLookPathFn, runCloneDB, runCloneChown
	t.Cleanup(func() {
		execCommandFn, execLookPathFn, runCloneDB, runCloneChown = origExec, origLook, origDB, origChown
	})
	rec := filepath.Join(t.TempDir(), "sql")
	execLookPathFn = func(n string) (string, error) { return "/fake/" + n, nil }
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		if name == "rsync" {
			return exec.Command("cp", "-a", strings.TrimSuffix(args[2], "/")+"/.", args[3])
		}
		return exec.Command("sh", "-c", `echo "db=$2" >> "$1"; in=$(cat); echo "$in" >> "$1"; case "$in" in *"SELECT blog_id"*) printf '1\n3\n';; esac`, "sh", rec, args[len(args)-1])
	}
	runCloneDB = func(_, _, _, _ string, _ *strings.Builder) error { return nil }
	runCloneChown = func(string) {}

	clone := func(extra string) (string, *CloneResult) {
		src, dst := t.TempDir(), filepath.Join(t.TempDir(), "public_html")
		conf := "<?php\ndefine('DB_NAME', 'net');\n" + extra + "$table_prefix = 'wx_';\nrequire_once ABSPATH . 'wp-settings.php';\n"
		if err := os.WriteFile(filepath.Join(src, "wp-config.php"), []byte(conf), 0o600); err != nil {
			t.Fatal(err)
		}
		res := Clone(CloneRequest{SourceDomain: "net.test", TargetDomain: "staging.net.test", SourceRoot: src, TargetRoot: dst, SourceDB: "net", TargetDB: "copy"})
		b, _ := os.ReadFile(filepath.Join(dst, "wp-config.php"))
		return string(b), res
	}

	conf, res := clone("define('WP_ALLOW_MULTISITE', true);\n")
	if res.Error != "" || !strings.Contains(conf, "define('WP_HOME', 'https://staging.net.test')") {
		t.Fatalf("control, single site: %+v\n%s", res, conf)
	}
	_ = os.Remove(rec)

	conf, res = clone("define('MULTISITE', true);\ndefine('SUBDOMAIN_INSTALL', true);\ndefine('DOMAIN_CURRENT_SITE', 'net.test');\n")
	if res.Error != "" {
		t.Errorf("error: %s", res.Error)
	}
	if !strings.Contains(conf, "define('DOMAIN_CURRENT_SITE', 'staging.net.test')") || strings.Contains(conf, "WP_HOME") {
		t.Errorf("wp-config.php of the clone:\n%s", conf)
	}
	sql, _ := os.ReadFile(rec)
	for _, want := range []string{"db=copy", "UPDATE `wx_site` SET domain='staging.net.test'", "UPDATE `wx_blogs`", "UPDATE `wx_options`", "UPDATE `wx_3_options`", "UPDATE `wx_sitemeta`"} {
		if !strings.Contains(string(sql), want) {
			t.Errorf("the network's tables: no %q in\n%s", want, sql)
		}
	}
}
