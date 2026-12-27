package migrate

import (
	"os"
	"path/filepath"
	"testing"
)

// F73040: a document root such as /home/alice/shop.test/public_html was cut at
// "/public_html" and became the main site's directory, so the addon domain was
// imported with a copy of the main site, its wp-config.php included.
func TestCPanelImportDocRootNamedPublicHTMLBelowHome(t *testing.T) {
	arc := filepath.Join(t.TempDir(), "cpmove-alice.tar.gz")
	writeCPanelBackup(t, arc, map[string]string{
		"cpmove-alice/userdata/main":                                 "main_domain: main.test\n",
		"cpmove-alice/userdata/shop.test":                            "documentroot: /home/alice/shop.test/public_html\nhomedir: /home/alice\n",
		"cpmove-alice/userdata/old.test":                             "documentroot: /home2/alice/sites/old.test/public_html\n",
		"cpmove-alice/userdata/gone.test":                            "documentroot: /home/alice/gone.test/public_html\n",
		"cpmove-alice/userdata/nested.test":                          "documentroot: /home/alice/public_html/nested\n",
		"cpmove-alice/homedir/public_html/index.html":                "MAIN",
		"cpmove-alice/homedir/public_html/wp-config.php":             "SECRET",
		"cpmove-alice/homedir/public_html/nested/index.html":         "NESTED",
		"cpmove-alice/homedir/shop.test/public_html/index.html":      "SHOP",
		"cpmove-alice/homedir/sites/old.test/public_html/index.html": "OLD",
	})
	dst := t.TempDir()
	res, err := ImportCPanelBackup(arc, dst, false)
	if err != nil {
		t.Fatal(err)
	}
	if m, n := readImported(dst, "main.test", "index.html"), readImported(dst, "nested.test", "index.html"); m != "MAIN" || n != "NESTED" {
		t.Fatalf("control: main=%q nested=%q errors=%v", m, n, res.Errors)
	}
	t.Log("CONTROL OK")
	for host, want := range map[string]string{"shop.test": "SHOP", "old.test": "OLD", "gone.test": ""} {
		if got := readImported(dst, host, "index.html"); got != want {
			t.Errorf("%s: EXPECTED: %q\nACTUAL: %q\nPROBLEM CONFIRMED", host, want, got)
		}
		if got := readImported(dst, host, "wp-config.php"); got != "" {
			t.Errorf("%s got the main site's wp-config.php", host)
		}
	}
}

// Home directories may be hashed (/home/a/alice); the userdata names the home.
func TestReadCPanelDocRootForms(t *testing.T) {
	for in, want := range map[string]string{
		"documentroot: /home/alice/public_html\n":                                        "public_html",
		"documentroot: /home/a/alice/public_html\n":                                      "public_html",
		"documentroot: /home/a/alice/public_html/x\nhomedir: /home/a/alice\n":            "public_html/x",
		"documentroot: /home/a/alice/shop.test/public_html\nhomedir: /home/a/alice\n":    "shop.test/public_html",
		"homedir: \"/usr/home/alice\"\ndocumentroot: /usr/home/alice/shop/public_html\n": "shop/public_html",
		"documentroot: /home/alice/public_html/alice/public_html\n":                      "public_html/alice/public_html",
		"documentroot: /home/alice/public_html.old\n":                                    "public_html.old",
	} {
		p := filepath.Join(t.TempDir(), "u")
		if err := os.WriteFile(p, []byte(in), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readCPanelDocRoot(p); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
