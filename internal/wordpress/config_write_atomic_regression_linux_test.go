package wordpress

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// F72950: wp-config.php and .htaccess were truncated before being rewritten, so
// a write that failed (disk full) lost the database credentials and salts.
func TestConfigRewriteFailureKeepsOldFile(t *testing.T) {
	// In a process of its own: the limit is process-wide, and the go tool's test
	// log failed the package when it was flushed while the limit was low.
	if os.Getenv("UWAS_TEST_FSIZE_CHILD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestConfigRewriteFailureKeepsOldFile$", "-test.v")
		cmd.Env = append(os.Environ(), "UWAS_TEST_FSIZE_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestConfigRewriteFailureKeepsOldFile") {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	restore := func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old) }
	defer restore()

	on := true
	pad := strings.Repeat("# padding\n", 1000)
	for _, tt := range []struct {
		name, file, content string
		run                 func(dir string) error
	}{
		{"SetDebugMode", "wp-config.php", "<?php\n" + pad + "require_once ABSPATH . 'wp-settings.php';\n",
			func(dir string) error { return SetDebugMode(dir, true) }},
		{"Harden htaccess", ".htaccess", pad,
			func(dir string) error { _, err := Harden(dir, HardenOptions{BlockDirListing: &on}); return err }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "wp-config.php"), []byte("<?php\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, tt.file)
			if err := os.WriteFile(p, []byte(tt.content), 0o640); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, 0o640); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadDir(dir)
			_ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 4096, Max: old.Max})
			err := tt.run(dir)
			restore()
			if err == nil {
				t.Fatal("the write past the size limit reported success")
			}
			if b, _ := os.ReadFile(p); string(b) != tt.content {
				t.Fatalf("failed rewrite left %d of %d bytes", len(b), len(tt.content))
			}
			if after, _ := os.ReadDir(dir); len(after) != len(before) {
				t.Fatalf("staged file left behind: %v", after)
			}
			// Without the limit the rewrite works and keeps the mode.
			if err := tt.run(dir); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(p)
			fi, _ := os.Stat(p)
			if string(b) == tt.content || fi.Mode().Perm() != 0o640 {
				t.Fatalf("rewrite: changed=%v mode=%o", string(b) != tt.content, fi.Mode().Perm())
			}
		})
	}
}

func TestWriteFileNoFollowStillRefusesSymlinkAndReadOnly(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	link := filepath.Join(dir, "wp-config.php")
	if err := os.WriteFile(victim, []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if err := writeFileNoFollow(link, []byte("x"), 0o600); err == nil {
		t.Fatal("wrote through a symlink")
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink replaced: %v %v", fi, err)
	}
	if os.Geteuid() == 0 {
		return
	}
	if err := os.Chmod(victim, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := writeFileNoFollow(victim, []byte("x"), 0o600); err == nil {
		t.Fatal("replaced a read-only file")
	}
	// The directory refuses new files, the config itself is writable.
	sub := filepath.Join(dir, "ro")
	p := filepath.Join(sub, "wp-config.php")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sub, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(sub, 0o755) }()
	if err := writeFileNoFollow(p, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "new" {
		t.Fatalf("got %q", b)
	}
}
