package sftpserver

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func openForWrite(t *testing.T, rt func(byte, []byte) (byte, uint32, []byte), path string, pflags uint32) {
	t.Helper()
	body := binary.BigEndian.AppendUint32(marshalString(path), pflags)
	typ, _, reply := rt(sshFXPOpen, append(body, marshalUint32(0)...))
	if typ != sshFXPHandle {
		t.Fatalf("open %s: status %d", path, statusCode(reply))
	}
	n := binary.BigEndian.Uint32(reply[:4])
	if _, _, b := rt(sshFXPClose, marshalString(string(reply[4:4+n]))); statusCode(b) != sshFXOK {
		t.Fatal("close failed")
	}
}

// F73127: UWAS runs as root, so files and directories created over its built-in
// SFTP server stayed root's: the site's PHP could not write into an uploaded
// directory or update an uploaded plugin. The panel's file manager gives the
// same content to the web root's owner (F44001).
func TestSFTPCreatedContentTakesTheSiteOwner(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.WriteFile(filepath.Join(root, "old.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldOwner, oldF, oldL := contentOwnerFn, fchownFn, lchownFn
	t.Cleanup(func() { contentOwnerFn, fchownFn, lchownFn = oldOwner, oldF, oldL })
	owned := map[string][2]int{}
	contentOwnerFn = func(*os.Root) (int, int, bool) { return 1001, 33, true }
	fchownFn = func(f *os.File, uid, gid int) error { owned[filepath.Base(f.Name())] = [2]int{uid, gid}; return nil }
	lchownFn = func(_ *os.Root, name string, uid, gid int) error { owned[name] = [2]int{uid, gid}; return nil }
	rt := pipeSFTP(t, root, false)

	openForWrite(t, rt, "old.txt", sshFXFWrite|sshFXFCreat|sshFXFTrunc)
	openForWrite(t, rt, "old.txt", sshFXFRead)
	if len(owned) != 0 {
		t.Fatalf("control: an existing file changed hands: %v", owned)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "old.txt")); len(b) != 0 {
		t.Fatalf("control: old.txt was not truncated: %q", b)
	}
	t.Log("CONTROL OK: an overwritten file keeps its owner")

	if _, _, b := rt(sshFXPMkDir, append(marshalString("uploads"), marshalUint32(0)...)); statusCode(b) != sshFXOK {
		t.Fatal("mkdir failed")
	}
	openForWrite(t, rt, "uploads/new.php", sshFXFWrite|sshFXFCreat|sshFXFTrunc)
	openForWrite(t, rt, "excl.php", sshFXFWrite|sshFXFCreat|sshFXFExclusive)
	for _, name := range []string{"uploads", "new.php", "excl.php"} {
		if got := owned[name]; got != [2]int{1001, 33} {
			t.Errorf("EXPECTED: %s handed to 1001:33\nACTUAL: %v (left with the server's account)\nPROBLEM CONFIRMED", name, got)
		}
	}
	// SSH_FXF_EXCL still refuses an existing file.
	body := binary.BigEndian.AppendUint32(marshalString("excl.php"), sshFXFWrite|sshFXFCreat|sshFXFExclusive)
	if typ, _, _ := rt(sshFXPOpen, append(body, marshalUint32(0)...)); typ != sshFXPStatus {
		t.Error("exclusive create opened an existing file")
	}
	if !t.Failed() {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}
