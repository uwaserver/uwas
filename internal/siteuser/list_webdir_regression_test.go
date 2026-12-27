package siteuser

import (
	"os"
	"path/filepath"
	"testing"
)

// F73251: the listed web directory was always <home>/public_html, a directory
// that does not exist for an app or a domain with a root of its own.
func TestListUsersReportsTheConfiguredDirectory(t *testing.T) {
	snap := saveHooks()
	defer restoreHooks(snap)
	runtimeGOOS = "linux"
	dir := t.TempDir()
	passwdPath, sshdConfigPath = filepath.Join(dir, "passwd"), filepath.Join(dir, "sshd_config")
	os.WriteFile(passwdPath, []byte("uwas-a--example:x:1:1::/var/www/a.example:/n\nuwas-app-x:x:2:2::/srv/x:/n\nuwas-old:x:3:3::/srv/old:/n\n"), 0o600)
	os.WriteFile(sshdConfigPath, []byte("Port 22\n"+
		renderSFTPMatchBlock("uwas-a--example", "/var/www/a.example", "/public_html")+
		renderSFTPMatchBlock("uwas-app-x", "/srv/x", "/current")), 0o600)
	want := map[string]string{
		"uwas-a--example": "/var/www/a.example/public_html",
		"uwas-app-x":      "/srv/x/current",
		"uwas-old":        "/srv/old/public_html", // no block: as before
	}
	users := ListUsers()
	if len(users) != 3 || users[0].WebDir != want[users[0].Username] {
		t.Fatalf("control: %+v", users)
	}
	t.Log("CONTROL OK")
	for _, u := range users {
		if u.WebDir != want[u.Username] {
			t.Errorf("EXPECTED: %s\nACTUAL: %s\nPROBLEM CONFIRMED", want[u.Username], u.WebDir)
		}
	}
}
