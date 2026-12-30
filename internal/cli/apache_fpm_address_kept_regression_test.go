package cli

import "testing"

// F73855: the closest directory's PHP-FPM address is used, but a later line
// that names none (AddHandler, php_admin_value) must not take it away, nor may
// it get lost in a block whose directories are not known here.
func TestApacheFPMAddressIsKept(t *testing.T) {
	const (
		fpm     = "SetHandler proxy:fcgi://127.0.0.1:9002\n"
		handler = "AddHandler application/x-httpd-php .php\n"
	)
	for name, c := range map[string]struct{ global, site string }{
		"server FPM, AddHandler in the site":  {"<FilesMatch \\.php$>\n" + fpm + "</FilesMatch>\n", handler},
		"server FPM, php_value in the site":   {fpm, "php_admin_value memory_limit 256M\n"},
		"AddHandler after the site's FPM":     {"", fpm + handler},
		"AddHandler for the document root":    {"", fpm + "<Directory /srv/a>\n" + handler + "</Directory>\n"},
		"FPM in a directory pattern":          {"", "<Directory /srv/*>\n" + fpm + "</Directory>\n"},
		"FPM in a DirectoryMatch":             {"", "<DirectoryMatch ^/srv/.*>\n" + fpm + "</DirectoryMatch>\n"},
		"FPM below the document root":         {"", "<Directory /srv/a/blog>\n" + fpm + "</Directory>\n"},
		"closest directory before a wide one": {"", "<Directory /srv/a>\n" + fpm + "</Directory>\n<Directory /srv>\nSetHandler proxy:fcgi://127.0.0.1:9001\n</Directory>\n"},
	} {
		d, _ := apacheSite(t, c.global, "*:80", c.site)
		if d.Type != "php" || d.PHP.FPMAddress != "127.0.0.1:9002" {
			t.Errorf("%s: type %s, fpm_address %q, want php and 127.0.0.1:9002", name, d.Type, d.PHP.FPMAddress)
		}
	}
}
