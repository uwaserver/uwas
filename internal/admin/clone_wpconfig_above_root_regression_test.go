package admin

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73560: the clone of a WordPress whose wp-config.php is above its web root
// had neither that file nor a database: it asked its first visitor to set
// WordPress up, and was reported as done.
func TestCloneCarriesWPConfigFromAboveTheRoot(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync not installed")
	}
	bin, web := t.TempDir(), t.TempDir()
	for _, name := range []string{"mysql", "mariadb", "mysqldump"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\ncase \"$*\" in *COUNT*) echo 0;; esac\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	src := filepath.Join(web, "shop.test", "public_html")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(src, "wp-load.php"):                "<?php\n",
		filepath.Join(web, "shop.test", "wp-config.php"): "<?php\ndefine('DB_NAME', 'shop');\ndefine('DB_USER', 'shop');\ndefine('DB_PASSWORD', 'secret');\nrequire_once ABSPATH . 'wp-settings.php';\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := newHostConflictEnv(t, []config.Domain{{Host: "shop.test", Type: "php", Root: src}})
	e.s.configMu.Lock()
	e.s.config.Global.WebRoot = web
	e.s.configMu.Unlock()
	w := httptest.NewRecorder()
	e.s.handleClone(w, withAdminContext(httptest.NewRequest("POST", "/", strings.NewReader(`{"source_domain":"shop.test","target_domain":"new.test"}`))))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"done"`) {
		t.Fatalf("control: %d %s", w.Code, w.Body)
	}
	got, _ := os.ReadFile(filepath.Join(web, "new.test", "public_html", "wp-config.php"))
	if !strings.Contains(string(got), "define('DB_NAME', 'new_test_db')") || !strings.Contains(string(got), "https://new.test") {
		t.Errorf("the clone's wp-config.php: %q\nanswer: %s", got, w.Body)
	}
	if src, _ := os.ReadFile(filepath.Join(web, "shop.test", "wp-config.php")); !strings.Contains(string(src), "'shop'") {
		t.Error("the source's wp-config.php changed")
	}
}
