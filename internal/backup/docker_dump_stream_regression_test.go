package backup

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testDockerDump(sql string) DockerDump {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, sql)
		return err
	}
}

// F73612: a dump that breaks off is left out of the archive, reported, and does
// not take the other containers' dumps with it.
func TestBrokenDockerDumpIsLeftOutAndReported(t *testing.T) {
	origDump, origDocker := dumpAllDatabasesFunc, dockerDumpFn
	t.Cleanup(func() { dumpAllDatabasesFunc, dockerDumpFn = origDump, origDocker })
	dumpAllDatabasesFunc = testDumpAllHook(func() ([]byte, error) { return nil, exec.ErrNotFound })
	SetDockerDumpFunc(func() (map[string]DockerDump, error) {
		return map[string]DockerDump{
			"shop": testDockerDump("-- shop"),
			"blog": func(w io.Writer) error {
				_, _ = io.WriteString(w, "-- half of blog")
				return errors.New("lost connection")
			},
		}, nil
	})
	m, mp := testManager(t)
	cfg := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(cfg, []byte("global:\n  log_level: info\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.SetPaths(cfg, "")
	info, err := m.CreateBackup("mem")
	if err != nil {
		t.Fatal(err)
	}
	names := strings.Join(tarEntryNames(t, mp.files[info.Name]), " ")
	if !strings.Contains(names, "databases/docker-shop.sql") || strings.Contains(names, "docker-blog") {
		t.Errorf("archive holds %s", names)
	}
	if w := strings.Join(info.Warnings, "; "); !strings.Contains(w, "blog: lost connection") {
		t.Errorf("warnings = %q", w)
	}
	if _, err := mp.List(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// F73612: the site backup held a container database's dump in memory.
func TestSiteDockerDumpIsNotHeldInMemory(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexec head -c 67108864 /dev/zero\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := os.CreateTemp(t.TempDir(), "dump")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := dumpSiteDatabase("shop", "shopdb", out); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if st, _ := out.Stat(); st.Size() != 64<<20 {
		t.Fatalf("dump = %d bytes, want %d", st.Size(), 64<<20)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 8<<20 {
		t.Errorf("a 64 MB dump went through %d MB of memory", used>>20)
	}
}
