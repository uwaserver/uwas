package sftpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func longnameOf(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	_, rest := readString(encodeName(filepath.Base(path), info))
	long, _ := readString(rest)
	return long
}

// F73764: "ls -l" in the sftp client prints the server's long name. It showed a
// file of an earlier year with a time of day and no year, as if it were recent,
// and Go's own mode letters for links and setgid directories.
func TestLongnameReadsLikeLs(t *testing.T) {
	dir := t.TempDir()
	recent, old := filepath.Join(dir, "recent"), filepath.Join(dir, "old")
	for _, p := range []string{recent, old} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hourAgo := time.Now().Add(-time.Hour)
	past := time.Date(2019, 3, 7, 10, 30, 0, 0, time.Local)
	if err := os.Chtimes(recent, hourAgo, hourAgo); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	link, shared := filepath.Join(dir, "link"), filepath.Join(dir, "shared")
	if err := os.Symlink("recent", link); err != nil {
		t.Skip(err)
	}
	if err := os.Mkdir(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o755|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	if got := longnameOf(t, recent); !strings.HasPrefix(got, "-rw------- 1 root root 0 ") || !strings.HasSuffix(got, hourAgo.Format("Jan _2 15:04")+" recent") {
		t.Fatalf("control: recent file = %q", got)
	}
	t.Log("CONTROL OK")
	o, l, s := longnameOf(t, old), longnameOf(t, link), longnameOf(t, shared)
	t.Logf("EXPECTED: ... Mar  7  2019 old; lrwxrwxrwx ...; drwxr-sr-x ...\nACTUAL: %s; %s; %s", o, l, s)
	if !strings.HasSuffix(o, "Mar  7  2019 old") || !strings.HasPrefix(l, "l") || !strings.HasPrefix(s, "drwxr-sr-x ") {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
