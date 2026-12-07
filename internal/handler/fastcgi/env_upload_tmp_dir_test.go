package fastcgi

import (
	"os"
	"path/filepath"
	"testing"
)

// #132: with the domain's .tmp present, uploads and temp files go there, the
// one temp directory open_basedir allows; without it nothing is set.
func TestBuildEnvSetsUploadTmpDirWhenDomainTmpExists(t *testing.T) {
	root := t.TempDir()
	if d := adminDirectives(t, uploadEnv(t, root, 0)); d["upload_tmp_dir"] != "" {
		t.Fatalf("upload_tmp_dir set without a .tmp dir: %q", d["upload_tmp_dir"])
	}
	if err := os.Mkdir(filepath.Join(root, ".tmp"), 0o770); err != nil {
		t.Fatal(err)
	}
	d := adminDirectives(t, uploadEnv(t, root, 0))
	want := filepath.Join(root, ".tmp")
	if d["upload_tmp_dir"] != want || d["sys_temp_dir"] != want {
		t.Fatalf("upload_tmp_dir=%q sys_temp_dir=%q, want %q", d["upload_tmp_dir"], d["sys_temp_dir"], want)
	}
}
