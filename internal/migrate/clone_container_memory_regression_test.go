package migrate

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// F73670: cloning a site whose database is in a UWAS container held the dump in
// memory, several times over.
func TestContainerCloneDumpDoesNotGoThroughMemory(t *testing.T) {
	const size = 48 << 20
	bin, tmp := t.TempDir(), t.TempDir()
	script := `#!/bin/sh
case "$*" in
inspect*) echo mariadb:11;;
*mariadb-dump*) exec head -c 50331648 /dev/zero;;
*--binary-mode*) [ "$(wc -c)" -eq 50331648 ] && : > "$FAKE_DIR/imported";;
*) echo 0;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_DIR", bin)
	t.Setenv("TMPDIR", tmp)
	var log strings.Builder
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	err := cloneDBInContainer("c1", "src", "dst", "u", "p", &log)
	runtime.ReadMemStats(&after)
	if _, serr := os.Stat(filepath.Join(bin, "imported")); err != nil || serr != nil || !strings.Contains(log.String(), "50331648 bytes") {
		t.Fatalf("control: %v %v\n%s", err, serr, log.String())
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > size/3 {
		t.Errorf("clone of a %d MB dump allocated %d MB, want less than a third of it", size>>20, used>>20)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("left in the temp directory: %v", left)
	}
}
