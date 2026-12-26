package sftpserver

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// F72942: Shutdown waited for the connection goroutines but not for the
// session goroutines they start, so an SFTP request in progress went on
// changing files after Shutdown had returned.
func TestShutdownWaitsForRequestInProgress(t *testing.T) {
	root := t.TempDir()
	parked, release := make(chan struct{}), make(chan struct{})
	prev := afterResolve
	afterResolve = func() { close(parked); <-release }
	s, addr := startTestServer(t, map[string]User{"user": {Password: "pass", Root: root}})
	client, sc := openSFTPSession(t, addr, "user", "pass")
	defer client.Close()
	sc.sendInit()
	if _, _, _, err := sc.recvPacket(); err != nil {
		t.Fatalf("init: %v", err)
	}
	if err := sc.sendPacket(sshFXPMkDir, 1, append(marshalString("late"), 0, 0, 0, 0)); err != nil {
		t.Fatal(err)
	}
	<-parked

	done := make(chan struct{})
	go func() { s.Shutdown(); close(done) }()
	select {
	case <-done:
		close(release)
		t.Fatal("Shutdown returned while an SFTP request was still running")
	case <-time.After(500 * time.Millisecond): // passing branch only
	}
	close(release)
	select {
	case <-done:
	case <-time.After(20 * time.Second): // failure guard only
		t.Fatal("Shutdown did not return after the request finished")
	}
	afterResolve = prev // no session goroutine is left to read it
	if _, err := os.Stat(filepath.Join(root, "late")); err != nil {
		t.Fatalf("the request in progress did not finish: %v", err)
	}
}
