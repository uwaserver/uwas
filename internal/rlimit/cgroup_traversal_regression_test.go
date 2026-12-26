package rlimit

import (
	"os"
	"testing"
)

// F72761: Apply and Remove must reject empty, ".", or ".." domain names so
// cgroup paths cannot escape cgroupBase (/sys/fs/cgroup/uwas).
func TestCgroupRejectsDotAndEmptyDomain(t *testing.T) {
	origGOOS := runtimeGOOS
	origMkdir := osMkdirAllFn
	origWrite := osWriteFileFn
	origRead := osReadFileFn
	origStat := osStatFn
	origRemove := osRemoveFn
	t.Cleanup(func() {
		runtimeGOOS = origGOOS
		osMkdirAllFn = origMkdir
		osWriteFileFn = origWrite
		osReadFileFn = origRead
		osStatFn = origStat
		osRemoveFn = origRemove
	})

	runtimeGOOS = func() string { return "linux" }
	var touched []string
	osMkdirAllFn = func(p string, _ os.FileMode) error {
		touched = append(touched, p)
		return nil
	}
	osWriteFileFn = func(p string, _ []byte, _ os.FileMode) error {
		touched = append(touched, p)
		return nil
	}
	osReadFileFn = func(string) ([]byte, error) { return []byte("cpu memory pids"), nil }
	osStatFn = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	osRemoveFn = func(p string) error {
		touched = append(touched, p)
		return nil
	}

	for _, bad := range []string{"", ".", "..", "..."} {
		touched = nil
		if p, err := Apply(bad, Limits{MemoryMB: 64}); err == nil {
			t.Fatalf("Apply(%q) succeeded with path=%q (touched=%v), want error", bad, p, touched)
		}
		if err := Remove(bad); err == nil {
			t.Fatalf("Remove(%q) succeeded (touched=%v), want error", bad, touched)
		}
	}
}
