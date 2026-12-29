package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73551: cloning a WordPress whose database is in a UWAS container copied the
// database of that name from this machine's own server, or none, and pointed
// the clone's wp-config.php at the own server.
func TestCloneCopiesDatabaseInsideItsContainer(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync not installed")
	}
	bin, rec := t.TempDir(), t.TempDir()
	client := "#!/bin/sh\necho \"$0 $*\" >> " + rec + "/native\ncase \"$*\" in *COUNT*) echo 0;; esac\n"
	for name, script := range map[string]string{
		"mysql": client, "mariadb": client, "mysqldump": client,
		"docker": `#!/bin/sh
case "$1" in
ps) echo '{"ID":"abc","Names":"uwas-db-shop","Image":"mariadb:11","Status":"Up","Ports":"127.0.0.1:3307->3306/tcp","State":"running"}';;
inspect) echo mariadb:11;;
exec)
  case "$*" in
  *mariadb-dump*) echo 'CREATE TABLE shop_data (i int);';;
  *) in=$(cat); echo "$*
$in" >> ` + rec + `/docker
     case "$in" in *COUNT*) echo 0;; *SCHEMA_NAME*) echo wordpress;; esac;;
  esac;;
*) exit 1;;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	web := t.TempDir()
	src := filepath.Join(web, "shop.test", "public_html")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := func(host string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, "wp-config.php"), []byte("<?php\ndefine('DB_NAME', 'wordpress');\ndefine('DB_USER', 'wordpress');\n"+
			"define('DB_PASSWORD', 'secret');\ndefine('DB_HOST', '"+host+"');\nrequire_once ABSPATH . 'wp-settings.php';\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := newHostConflictEnv(t, []config.Domain{{Host: "shop.test", Type: "php", Root: src}})
	e.s.configMu.Lock()
	e.s.config.Global.WebRoot = web
	e.s.configMu.Unlock()
	clone := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/v1/clone", strings.NewReader(`{"source_domain":"shop.test","target_domain":"`+target+`"}`))
		e.s.handleClone(w, withAdminContext(r))
		return w
	}

	conf("db.example.net")
	if w := clone("far.shop.test"); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "db.example.net") {
		t.Errorf("database on another server: %d %s, want 422 naming it", w.Code, w.Body)
	}
	_ = os.Remove(filepath.Join(rec, "native"))

	conf("127.0.0.1:3307")
	w := clone("new.shop.test")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"done"`) || strings.Contains(w.Body.String(), `"error"`) {
		t.Fatalf("clone: %d %s", w.Code, w.Body)
	}
	got, _ := os.ReadFile(filepath.Join(web, "new.shop.test", "public_html", "wp-config.php"))
	for _, want := range []string{"define('DB_HOST', '127.0.0.1:3307')", "define('DB_NAME', 'new_shop_test_db')", "define('DB_USER', 'new_shop_test_db')"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("the clone's wp-config.php lacks %s:\n%s", want, got)
		}
	}
	docker, _ := os.ReadFile(filepath.Join(rec, "docker"))
	if !strings.Contains(string(docker), "CREATE DATABASE `new_shop_test_db`") || !strings.Contains(string(docker), "shop_data") {
		t.Errorf("nothing was imported in the container:\n%s", docker)
	}
	if native, err := os.ReadFile(filepath.Join(rec, "native")); err == nil {
		t.Errorf("the own server was used:\n%s", native)
	}
}
