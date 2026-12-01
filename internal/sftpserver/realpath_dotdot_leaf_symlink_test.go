package sftpserver

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// F70900: OpenSSH's sftp and PuTTY's psftp send REALPATH(pwd + "/..") for
// "cd ..". safePath rejects any ".." component, so every such cd went to "/".
func TestRealPathResolvesDotDotInsideChroot(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
	os.MkdirAll(filepath.Join(root, "a", "c"), 0o755)
	rt := pipeSFTP(t, root, false)
	for in, want := range map[string]string{
		"/a/b/..":             "/a",
		"/a/b/../c":           "/a/c",
		"/a/b":                "/a/b",
		"/../../etc":          "/", // above the chroot: falls back to "/"
		"/a/../../etc/passwd": "/",
	} {
		typ, _, b := rt(sshFXPRealPath, marshalString(in))
		if typ != sshFXPName {
			t.Fatalf("REALPATH(%q): reply type %d", in, typ)
		}
		n := binary.BigEndian.Uint32(b[4:8])
		if got := string(b[8 : 8+n]); got != want {
			t.Errorf("REALPATH(%q) = %q, want %q", in, got, want)
		}
	}
}

// F70901: a file symlink with an absolute target inside the chroot (a deploy's
// ".env -> /home/u/shared/.env") could be STATed but not opened or chmodded:
// os.Root refuses absolute links unless the leaf is resolved first.
func TestOpenSetStatThroughAbsoluteLeafSymlinkInsideChroot(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	target := filepath.Join(root, "shared", ".env")
	os.MkdirAll(filepath.Dir(target), 0o755)
	os.WriteFile(target, []byte("IN-ROOT"), 0o644)
	os.WriteFile(filepath.Join(outside, "secret"), []byte("OUTSIDE"), 0o600)
	os.Symlink(target, filepath.Join(root, ".env"))
	os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "out"))
	rt := pipeSFTP(t, root, false)
	openRead := func(p string) (byte, []byte) {
		typ, _, b := rt(sshFXPOpen, append(marshalString(p), append(marshalUint32(sshFXFRead), marshalUint32(0)...)...))
		return typ, b
	}

	typ, b := openRead(".env")
	if typ != sshFXPHandle {
		t.Fatalf("OPEN .env: status %d", statusCode(b))
	}
	h, _ := readString(b)
	typ, _, b = rt(sshFXPRead, append(marshalString(h), append(marshalUint64(0), marshalUint32(64)...)...))
	if typ != sshFXPData || string(b[4:]) != "IN-ROOT" {
		t.Errorf("READ .env: type %d", typ)
	}
	if _, _, b := rt(sshFXPSetStat, append(marshalString(".env"), permAttrs(0o600)...)); statusCode(b) != sshFXOK {
		t.Errorf("SETSTAT .env: status %d", statusCode(b))
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o600 {
		t.Errorf("target mode %v, want 0600", fi.Mode().Perm())
	}
	if typ, _ := openRead("out"); typ == sshFXPHandle {
		t.Error("OPEN reached a file outside the chroot")
	}
}
