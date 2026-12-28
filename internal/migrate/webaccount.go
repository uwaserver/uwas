package migrate

import (
	"os/exec"
	"os/user"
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

// chownToWebAccount hands a copied site to the account PHP runs as. RHEL and its
// relatives have no www-data: chown failed there, and PHP could not write to the
// site, nor read its wp-config.php (F73481).
func chownToWebAccount(root string) error {
	account := webAccount()
	return exec.Command("chown", "-R", account+":"+account, root).Run()
}
