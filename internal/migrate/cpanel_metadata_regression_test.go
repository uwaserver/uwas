package migrate

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func cpanelMetadataArchive(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cpmove-alice.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	add := func(name, body, link string, typ byte, mode int64) {
		if err := tw.WriteHeader(&tar.Header{Name: "cpmove-alice/" + name, Typeflag: typ, Mode: mode, Size: int64(len(body)), Linkname: link}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	add("userdata/main", "main_domain: main.test\n", "", tar.TypeReg, 0o644)
	add("homedir/public_html/index.php", "MAIN", "", tar.TypeReg, 0o644)
	add("homedir/public_html/wp-config.php", "SECRET", "", tar.TypeReg, 0o600)
	add("homedir/public_html/media", "", "/etc", tar.TypeSymlink, 0o777)
	add("homedir/public_html/hard.php", "", "cpmove-alice/homedir/public_html/index.php", tar.TypeLink, 0o644)
	add("homedir/www", "", "public_html", tar.TypeSymlink, 0o777)
	_ = tw.Close()
	_ = gz.Close()
	_ = f.Close()
	return p
}

// F72892: imported files stayed with root, so PHP could not write to the site;
// a private file became readable by every account, and links vanished unreported.
func TestCPanelImportOwnershipModesAndLinks(t *testing.T) {
	var chowned []string
	orig := runChown
	runChown = func(root string) error { chowned = append(chowned, root); return nil }
	defer func() { runChown = orig }()

	dst := t.TempDir()
	res, err := ImportCPanelBackup(cpanelMetadataArchive(t), dst, false)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dst, "main.test", "public_html")
	if !slices.Equal(chowned, []string{root}) {
		t.Errorf("handed to the web account: %q, want only %s", chowned, root)
	}
	for name, want := range map[string]os.FileMode{"index.php": 0o644, "wp-config.php": 0o600} {
		st, err := os.Stat(filepath.Join(root, name))
		if err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want mode %o", name, st, err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "media")); !os.IsNotExist(err) {
		t.Errorf("a symlink from the archive was created: %v", err)
	}
	all := strings.Join(res.Errors, "\n")
	if !strings.Contains(all, "public_html/media -> /etc") || !strings.Contains(all, "public_html/hard.php") {
		t.Errorf("links in the site not reported: %q", all)
	}
	if strings.Contains(all, "homedir/www") {
		t.Errorf("a link outside the site was reported: %q", all)
	}
}
