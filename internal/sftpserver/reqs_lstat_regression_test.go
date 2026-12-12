package sftpserver

import (
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func startRegressionSFTP(t *testing.T, root string) (*Server, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	hash, err := bcrypt.GenerateFromPassword([]byte("pass"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Listen:  addr,
		HostKey: filepath.Join(t.TempDir(), "host_key"),
		Users:   map[string]User{"u": {Password: string(hash), Root: root}},
	}, logger.New("error", "text"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	return srv, addr
}

// F72713: handleSession must drain reqs after accepting subsystem:sftp so
// >16 channel requests cannot deadlock x/crypto/ssh mux.loop() and hang Shutdown().
func TestSFTPSessionDrainsChannelRequestsAndShutsDown(t *testing.T) {
	srv, addr := startRegressionSFTP(t, t.TempDir())
	c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "u",
		Auth:            []ssh.AuthMethod{ssh.Password("pass")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         3 * time.Second,
	})
	if err != nil {
		srv.Shutdown()
		t.Fatal(err)
	}
	ch, reqs, err := c.OpenChannel("session", nil)
	if err != nil {
		c.Close()
		srv.Shutdown()
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	if ok, err := ch.SendRequest("subsystem", true, append([]byte{0, 0, 0, 4}, []byte("sftp")...)); err != nil || !ok {
		c.Close()
		srv.Shutdown()
		t.Fatalf("subsystem sftp: ok=%v err=%v", ok, err)
	}

	// Sending >16 wantReply=true requests proves reqs is actively drained.
	for i := range 24 {
		if rep, err := ch.SendRequest("keepalive@openssh.com", true, nil); err != nil || rep {
			c.Close()
			srv.Shutdown()
			t.Fatalf("req %d: rep=%v err=%v", i, rep, err)
		}
	}

	done := make(chan struct{})
	go func() {
		srv.Shutdown()
		close(done)
	}()
	select {
	case <-done:
		c.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown() hung after >16 channel requests")
	}
}

// F72714: SSH_FXP_LSTAT must not follow symlinks and must stat in-chroot,
// dangling, and outside-pointing symlinks as S_IFLNK.
func TestSFTPLStatDoesNotFollowSymlinks(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "target.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.txt", filepath.Join(root, "inlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "outlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing.txt", filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}

	srv, addr := startRegressionSFTP(t, root)
	defer srv.Shutdown()

	c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "u",
		Auth:            []ssh.AuthMethod{ssh.Password("pass")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         3 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	ch, reqs, err := c.OpenChannel("session", nil)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	if ok, err := ch.SendRequest("subsystem", true, append([]byte{0, 0, 0, 4}, []byte("sftp")...)); err != nil || !ok {
		t.Fatalf("subsystem sftp: ok=%v err=%v", ok, err)
	}

	send := func(typ byte, body []byte) {
		hdr := make([]byte, 5)
		binary.BigEndian.PutUint32(hdr[0:4], uint32(1+len(body)))
		hdr[4] = typ
		if _, err := ch.Write(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := ch.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	recv := func() (byte, []byte) {
		lb := make([]byte, 4)
		if _, err := io.ReadFull(ch, lb); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, binary.BigEndian.Uint32(lb))
		if _, err := io.ReadFull(ch, buf); err != nil {
			t.Fatal(err)
		}
		return buf[0], buf[1:]
	}
	statMode := func(typ byte, id uint32, p string) (byte, uint32) {
		body := make([]byte, 8+len(p))
		binary.BigEndian.PutUint32(body[0:4], id)
		binary.BigEndian.PutUint32(body[4:8], uint32(len(p)))
		copy(body[8:], p)
		send(typ, body)
		rt, rb := recv()
		if rt != sshFXPAttrs {
			return rt, 0
		}
		flags := binary.BigEndian.Uint32(rb[4:8])
		off := 8
		if flags&0x01 != 0 {
			off += 8
		}
		if flags&0x02 != 0 {
			off += 8
		}
		return rt, binary.BigEndian.Uint32(rb[off : off+4])
	}

	send(sshFXPInit, []byte{0, 0, 0, 3})
	recv()

	for i, p := range []string{"/inlink", "/outlink", "/dangling"} {
		rt, mode := statMode(sshFXPLStat, uint32(i+1), p)
		if rt != sshFXPAttrs || (mode&0o170000) != 0o120000 {
			t.Errorf("LSTAT %s: typ=%d fmt=%#o, want ATTRS + S_IFLNK", p, rt, mode&0o170000)
		}
	}
	if rt, mode := statMode(sshFXPStat, 10, "/inlink"); rt != sshFXPAttrs || (mode&0o170000) != 0o100000 {
		t.Errorf("STAT /inlink: typ=%d fmt=%#o, want ATTRS + S_IFREG", rt, mode&0o170000)
	}
	if rt, _ := statMode(sshFXPStat, 11, "/outlink"); rt == sshFXPAttrs {
		t.Error("STAT /outlink unexpectedly succeeded for outside symlink")
	}
}
