package fastcgi

import (
	"os"
	"path/filepath"
	"testing"
)

// #132: with the domain's .tmp present, uploads and temp files go there, the
// one temp directory open_basedir allows.
//
// Without it the directives are still sent, pointing at a directory nobody can
// create: a php-fpm worker keeps the previous request's PHP_ADMIN_VALUE, so a
// domain that sent nothing wrote its uploads into the .tmp of whichever domain
// the worker served last. A symlinked .tmp is treated as missing.
func TestBuildEnvSetsUploadTmpDirWhenDomainTmpExists(t *testing.T) {
	root := t.TempDir()
	d := adminDirectives(t, uploadEnv(t, root, 0))
	if d["upload_tmp_dir"] != noTempDir || d["sys_temp_dir"] != noTempDir {
		t.Fatalf("without .tmp: upload_tmp_dir=%q sys_temp_dir=%q, want %q", d["upload_tmp_dir"], d["sys_temp_dir"], noTempDir)
	}

	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(root, ".tmp")); err != nil {
		t.Fatal(err)
	}
	d = adminDirectives(t, uploadEnv(t, root, 0))
	if d["upload_tmp_dir"] != noTempDir || d["sys_temp_dir"] != noTempDir {
		t.Fatalf("symlinked .tmp: upload_tmp_dir=%q sys_temp_dir=%q, want %q", d["upload_tmp_dir"], d["sys_temp_dir"], noTempDir)
	}
	if err := os.Remove(filepath.Join(root, ".tmp")); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(filepath.Join(root, ".tmp"), 0o770); err != nil {
		t.Fatal(err)
	}
	d = adminDirectives(t, uploadEnv(t, root, 0))
	want := filepath.Join(root, ".tmp")
	if d["upload_tmp_dir"] != want || d["sys_temp_dir"] != want {
		t.Fatalf("upload_tmp_dir=%q sys_temp_dir=%q, want %q", d["upload_tmp_dir"], d["sys_temp_dir"], want)
	}
}
