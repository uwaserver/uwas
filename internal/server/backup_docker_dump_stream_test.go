package server

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// F73612: the full backup held every container's whole dump in memory at once,
// so a database larger than the free memory got UWAS killed.
func TestFullBackupStreamsDockerDumps(t *testing.T) {
	head := "/usr/bin/head"
	if _, err := os.Stat(head); err != nil {
		t.Skip("no " + head)
	}
	e := newF64600Env(t, true)
	script := `#!/bin/sh
case "$1" in
ps) echo '{"ID":"abc","Names":"uwas-db-shop","Image":"mariadb:11","Status":"Up","Ports":"","State":"running"}';;
exec) exec ` + head + ` -c 67108864 /dev/zero;;
esac
`
	if err := os.WriteFile(filepath.Join(e.binDir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	info, err := e.s.backupMgr.CreateBackup("local")
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if len(info.Warnings) != 0 || info.Size < 60<<10 { // 64 MB of zeros, compressed
		t.Fatalf("control: size %d, warnings %v; want the dump in it", info.Size, info.Warnings)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 24<<20 {
		t.Errorf("a 64 MB dump went through %d MB of memory", used>>20)
	}
}
