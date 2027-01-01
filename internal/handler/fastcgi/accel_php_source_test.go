package fastcgi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// X-Accel-Redirect names a URI. nginx runs a script it leads to and refuses
// one with ".." in it; answering with the file gave out the script's source,
// for example wp-config.php through a download script that appends the
// visitor's file name to a folder.
func TestXAccelRedirectNeverServesPHPSource(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"files/a.pdf", "files/v1..2.pdf", "private.txt", "wp-config.php", "Config.PHP", "old.phtml", "wp-config.php.bak"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("FILE "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, ok := range []string{"files/a.pdf", "files/v1..2.pdf"} {
		if rec := serveAccel(t, root, "/"+ok); rec.Body.String() != "FILE "+ok {
			t.Fatalf("control %s: %d %q", ok, rec.Code, rec.Body.String())
		}
	}
	for _, accel := range []string{
		"/wp-config.php", "/Config.PHP", "/old.phtml", "/wp-config.php.bak", "/wp-config%2ephp", "/wp-config.php?x=1",
		"/files/../wp-config.php", "/files/../private.txt", "/files/%2e%2e/private.txt", "/files/..%2fprivate.txt",
	} {
		if rec := serveAccel(t, root, accel); strings.Contains(rec.Body.String(), "FILE ") {
			t.Errorf("X-Accel-Redirect %q gave out %q", accel, rec.Body.String())
		}
	}
}

// X-Sendfile names a file, as with Apache's mod_xsendfile, which sends any file
// within the allowed roots as it is.
func TestXSendfileMayNameAnyFileInTheRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "stored.php"), []byte("STORED"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := serveAccel(t, root, "\r\nX-Sendfile: "+filepath.Join(root, "stored.php"))
	if rec.Code != 200 || rec.Body.String() != "STORED" {
		t.Errorf("%d %q", rec.Code, rec.Body.String())
	}
}
