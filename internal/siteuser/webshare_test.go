//go:build unix

package siteuser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Opening an SFTP account for a WordPress site made the site user the owner of
// everything, and PHP, left with the group's rights on a 755 uploads directory,
// could not store a file any more.
func TestSFTPAccountKeepsTheSiteWritableForPHP(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("needs a uid other than root for the web account")
	}
	for name, webOwnsFiles := range map[string]bool{"web account's files": true, "someone else's files": false} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			webDir := filepath.Join(base, "wp.example.com", "public_html")
			uploads := filepath.Join(webDir, "wp-content", "uploads")
			if err := os.MkdirAll(uploads, 0o755); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(base, "outside")
			for p, mode := range map[string]os.FileMode{
				outside:                                0o600,
				filepath.Join(webDir, "index.php"):     0o644,
				filepath.Join(webDir, "readonly.php"):  0o444,
				filepath.Join(webDir, "wp-config.php"): 0o600,
			} {
				if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(p, mode); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(outside, filepath.Join(webDir, "link")); err != nil {
				t.Fatal(err)
			}
			uid := os.Getuid()
			if !webOwnsFiles {
				uid++
			}
			passwd := filepath.Join(base, "passwd")
			if err := os.WriteFile(passwd, []byte(fmt.Sprintf("www-data:x:%d:33::/var/www:/usr/sbin/nologin\n", uid)), 0o644); err != nil {
				t.Fatal(err)
			}
			old := passwdPath
			passwdPath = passwd
			t.Cleanup(func() { passwdPath = old })

			createForWebDir(t, webDir)

			want := map[string]os.FileMode{uploads: 0o775, filepath.Join(webDir, "index.php"): 0o664}
			if !webOwnsFiles {
				want = map[string]os.FileMode{uploads: 0o755, filepath.Join(webDir, "index.php"): 0o644}
			}
			want[filepath.Join(webDir, "readonly.php")] = 0o444
			want[filepath.Join(webDir, "wp-config.php")] = 0o640
			want[outside] = 0o600
			for p, mode := range want {
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				if fi.Mode().Perm() != mode {
					t.Errorf("%s is %04o, want %04o", filepath.Base(p), fi.Mode().Perm(), mode)
				}
			}
			conf, err := os.ReadFile(sshdConfigPath)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(conf), "ForceCommand internal-sftp -d /public_html -u 0002\n") {
				t.Errorf("what the site user uploads is not writable for PHP:\n%s", conf)
			}
			if got := sftpStartDir(string(conf), domainToUsername("wp.example.com")); got != "/public_html" {
				t.Errorf("start directory read back as %q", got)
			}
		})
	}
}
