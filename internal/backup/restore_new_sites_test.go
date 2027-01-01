package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A full restore on a new server left every site root's, and PHP could not read
// wp-config.php. Sites that were there before must keep their owners.
func TestFullRestoreHandsNewSitesToTheWebServer(t *testing.T) {
	m, _ := testManager(t)
	mp := newMemoryProvider("mem")
	m.providers["mem"] = mp
	base := t.TempDir()
	web := filepath.Join(base, "www")
	root := func(host string) string { return filepath.Join(web, host, "public_html") }
	if err := os.MkdirAll(root("there.example.com"), 0o755); err != nil {
		t.Fatal(err)
	}
	site := func(host, typ string) string {
		return "  - host: " + host + "\n    type: " + typ + "\n    root: " + root(host) + "\n    ssl:\n      mode: \"off\"\n"
	}
	cfg := "global:\n  web_root: " + web + "\ndomains:\n" + site("new.example.com", "php") + site("there.example.com", "php") + site("static.example.com", "static")

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range [][2]string{
		{"config/uwas.yaml", cfg},
		{"sites/new.example.com/public_html/wp-config.php", "x"},
		{"sites/new.example.com/public_html/a/b.php", "x"},
		{"sites/there.example.com/public_html/sub/index.php", "x"},
		{"sites/static.example.com/public_html/index.html", "x"},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: e[0], Typeflag: tar.TypeReg, Size: int64(len(e[1])), Mode: 0o600}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gw.Close()
	mp.files["uwas-backup-1.tar.gz"] = buf.Bytes()
	m.SetPaths(filepath.Join(base, "etc", "uwas.yaml"), "")
	m.SetDomainPaths(web, "", nil)

	oldUID, oldGive, oldOwned := geteuidFn, giveSiteToWebAccount, siteOwnedByRoot
	t.Cleanup(func() { geteuidFn, giveSiteToWebAccount, siteOwnedByRoot = oldUID, oldGive, oldOwned })
	geteuidFn = func() int { return 0 }
	siteOwnedByRoot = func(string) bool { return true }
	var given []string
	giveSiteToWebAccount = func(dir string) error {
		if _, err := os.Stat(filepath.Join(dir, "a", "b.php")); err != nil {
			t.Errorf("handed over before the files were there: %v", err)
		}
		given = append(given, dir)
		return nil
	}
	if err := m.RestoreBackup("uwas-backup-1.tar.gz", "mem"); err != nil {
		t.Fatal(err)
	}
	if want := []string{root("new.example.com")}; !slices.Equal(given, want) {
		t.Errorf("handed over %v, want %v", given, want)
	}
}
