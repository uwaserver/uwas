package migrate

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// F73554: a cPanel archive that carries the home directory as homedir.tar was
// imported as an account whose sites have no files.
func TestCPanelImportReadsHomedirTar(t *testing.T) {
	var home bytes.Buffer
	tw := tar.NewWriter(&home)
	for name, body := range map[string]string{"./public_html/index.php": "MAIN", "./addon.test/index.html": "ADDON", "../evil": "x"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	arc := filepath.Join(t.TempDir(), "cpmove-alice.tar.gz")
	writeCPanelBackup(t, arc, map[string]string{
		"cpmove-alice/userdata/main":              "---\naddon_domains:\n  addon.test: addon.example.com\ncp_user: alice\nmain_domain: example.com\n",
		"cpmove-alice/userdata/example.com":       "documentroot: /home/alice/public_html\n",
		"cpmove-alice/userdata/addon.example.com": "documentroot: /home/alice/addon.test\n",
		"cpmove-alice/homedir.tar":                home.String(),
	})
	dst := t.TempDir()
	res, err := ImportCPanelBackup(arc, dst, false)
	if err != nil {
		t.Fatal(err)
	}
	for site, want := range map[string]string{"example.com/public_html/index.php": "MAIN", "addon.test/public_html/index.html": "ADDON"} {
		if b, _ := os.ReadFile(filepath.Join(dst, site)); string(b) != want {
			t.Errorf("%s = %q, want %q (errors: %q)", site, b, want, res.Errors)
		}
	}
	if len(res.Domains) != 2 {
		t.Errorf("domains: %+v", res.Domains)
	}
}
