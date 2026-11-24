package pathsafe

import (
	"os"
	"path/filepath"
	"testing"
)

// TestOpenedWithinRejectsPathSwappedAfterStat: the handle is on a file outside
// the root (opened through a tenant symlink); the tenant then replaces the
// link with an in-root file after OpenedWithin compared the handle with the
// path. Containment must be judged on the opened file, not on what the path
// names by the time it is resolved again (F70100).
func TestOpenedWithinRejectsPathSwappedAfterStat(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "secret.txt")
	inside := filepath.Join(root, "page.html")
	link := filepath.Join(root, "link")
	if err := os.WriteFile(secret, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(link)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	orig := evalSymlinks
	t.Cleanup(func() { evalSymlinks = orig })
	swapped := false
	evalSymlinks = func(p string) (string, error) {
		if !swapped {
			swapped = true
			tmp := filepath.Join(root, ".swap")
			if err := os.Link(inside, tmp); err != nil {
				t.Fatalf("link: %v", err)
			}
			if err := os.Rename(tmp, link); err != nil {
				t.Fatalf("swap: %v", err)
			}
		}
		return orig(p)
	}

	if OpenedWithin(root, link, f) {
		t.Fatal("OpenedWithin accepted a handle on a file outside the root after the path was swapped")
	}

	// Control: an in-root handle is still accepted.
	evalSymlinks = orig
	g, err := os.Open(inside)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if !OpenedWithin(root, inside, g) {
		t.Fatal("OpenedWithin rejected an in-root handle")
	}
}
