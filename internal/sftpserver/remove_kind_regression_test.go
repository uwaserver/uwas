package sftpserver

import (
	"os"
	"path/filepath"
	"testing"
)

// F73416: RMDIR deleted files and symlinks, and REMOVE deleted directories. The
// protocol (draft-ietf-secsh-filexfer-02, 6.5 and 6.6) wants an error for both.
func TestSFTPRemoveAndRmdirCheckTheKind(t *testing.T) {
	root := t.TempDir()
	mk := func() {
		t.Helper()
		os.WriteFile(filepath.Join(root, "file"), []byte("x"), 0o644)
		os.Mkdir(filepath.Join(root, "dir"), 0o755)
		os.Mkdir(filepath.Join(root, "target"), 0o755)
		os.Symlink("target", filepath.Join(root, "link"))
	}
	mk()
	s, addr := startTestServer(t, map[string]User{"user": {Password: "pass", Root: root}})
	defer s.Stop()
	client, sftp := openSFTPSession(t, addr, "user", "pass")
	defer client.Close()
	defer sftp.ch.Close()
	sftp.sendInit()
	sftp.recvPacket()

	for i, tc := range []struct {
		op      byte
		opName  string
		name    string
		removed bool
	}{
		{sshFXPRemove, "REMOVE", "file", true},
		{sshFXPRemove, "REMOVE", "link", true},
		{sshFXPRmDir, "RMDIR", "dir", true},
		{sshFXPRmDir, "RMDIR", "file", false},
		{sshFXPRmDir, "RMDIR", "link", false},
		{sshFXPRemove, "REMOVE", "dir", false},
	} {
		mk()
		sftp.sendPacket(tc.op, uint32(100+i), marshalString(tc.name))
		_, _, payload, err := sftp.recvPacket()
		if err != nil {
			t.Fatal(err)
		}
		_, serr := os.Lstat(filepath.Join(root, tc.name))
		gone := os.IsNotExist(serr)
		ok := statusCode(payload) == sshFXOK
		if tc.removed {
			if !ok || !gone {
				t.Fatalf("control: %s %s: ok %v gone %v", tc.opName, tc.name, ok, gone)
			}
			t.Log("CONTROL OK")
		} else if ok || gone {
			t.Errorf("PROBLEM CONFIRMED: %s %s: EXPECTED an error, %s kept ACTUAL ok %v, gone %v", tc.opName, tc.name, tc.name, ok, gone)
		}
	}
}
