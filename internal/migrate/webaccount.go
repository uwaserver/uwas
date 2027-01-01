package migrate

import (
	"fmt"
	"os/exec"
	"os/user"
	"strings"

	"github.com/uwaserver/uwas/internal/siteuser"
)

// userExists is a seam for tests.
var userExists = func(name string) bool {
	_, err := user.Lookup(name)
	return err == nil
}

// webAccount names the account PHP runs as: the first conventional web account
// of this host, the rule the PHP-FPM pools use.
func webAccount() string {
	for _, n := range []string{"www-data", "nginx", "apache", "http"} {
		if userExists(n) {
			return n
		}
	}
	return "www-data"
}

// GiveDirToWebAccount gives dir itself to the account PHP runs as; what is in
// it stays as it is.
func GiveDirToWebAccount(dir string) error {
	out, err := exec.Command("chown", webAccount()+":"+webAccount(), dir).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// GiveTreeToWebAccount gives dir and everything in it to the account PHP runs
// as. Links are changed themselves, never what they point to.
func GiveTreeToWebAccount(dir string) error {
	out, err := exec.Command("chown", "-hR", webAccount()+":"+webAccount(), dir).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// chownToWebAccount hands a copied site to the account PHP runs as. RHEL and its
// relatives have no www-data: chown failed there, and PHP could not write to the
// site, nor read its wp-config.php (F73481).
func chownToWebAccount(root string) error {
	account := webAccount()
	if err := exec.Command("chown", "-R", account+":"+account, root).Run(); err != nil {
		return err
	}
	// A site that has an SFTP account stays that user's.
	_, err := siteuser.ReclaimWebDir(root)
	return err
}
