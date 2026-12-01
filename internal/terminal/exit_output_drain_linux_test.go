//go:build linux

package terminal

// F71000: output the shell printed just before exiting must reach a client
// that is momentarily behind. ServeHTTP closed the PTY master right after
// cmd.Wait, discarding what the PTY->WS pump had not read yet.
//
// net.Pipe behind a Hijacker makes a server write complete only when the
// client reads it. Gates are observed events: the pump parked writing
// FIRST-CHUNK, then ServeHTTP past cmd.Wait; only then does the client read.

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

type eodHijacker struct {
	http.ResponseWriter
	conn net.Conn
}

func (h *eodHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return h.conn, bufio.NewReadWriter(bufio.NewReader(h.conn), bufio.NewWriter(h.conn)), nil
}

type eodSession struct {
	cli  net.Conn
	br   *bufio.Reader
	done chan struct{}
	fifo string
}

func eodStart(t *testing.T) *eodSession {
	t.Helper()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "shell.sh")
	body := "#!/bin/sh\nprintf 'FIRST-CHUNK'\nread x < '" + fifo + "'\nprintf 'FINAL-OUTPUT'\nexit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	srvConn, cliConn := net.Pipe()
	req := httptest.NewRequest("GET", "http://term.test/terminal", nil)
	req.Host = "term.test"
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Origin", "http://term.test")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	s := &eodSession{cli: cliConn, br: bufio.NewReader(cliConn), done: make(chan struct{}), fifo: fifo}
	h := &Handler{Shell: script}
	go func() {
		defer close(s.done)
		h.ServeHTTP(&eodHijacker{ResponseWriter: httptest.NewRecorder(), conn: srvConn}, req)
	}()
	// Handshake response (bufrw.Flush blocks until read).
	for {
		line, err := s.br.ReadString('\n')
		if err != nil {
			t.Fatalf("handshake: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}
	t.Cleanup(func() { cliConn.Close(); <-s.done })
	return s
}

// release lets the shell print FINAL-OUTPUT and exit.
func (s *eodSession) release(t *testing.T) {
	f, err := os.OpenFile(s.fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("go\n"))
	f.Close()
}

// readAll reads server frames until a close frame or EOF; returns the text.
func (s *eodSession) readAll(t *testing.T) string {
	var acc strings.Builder
	_ = s.cli.SetReadDeadline(time.Now().Add(20 * time.Second))
	for {
		hdr := make([]byte, 2)
		if _, err := io.ReadFull(s.br, hdr); err != nil {
			return acc.String()
		}
		n := int(hdr[1] & 0x7F)
		if n == 126 {
			ext := make([]byte, 2)
			if _, err := io.ReadFull(s.br, ext); err != nil {
				return acc.String()
			}
			n = int(ext[0])<<8 | int(ext[1])
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(s.br, p); err != nil {
			return acc.String()
		}
		if hdr[0]&0x0F == 0x8 {
			return acc.String()
		}
		acc.Write(p)
	}
}

// eodWaitStack polls goroutine stacks until pred matches one (event wait).
func eodWaitStack(t *testing.T, what string, pred func(g string) bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	buf := make([]byte, 1<<20)
	for time.Now().Before(deadline) {
		n := runtime.Stack(buf, true)
		for _, g := range strings.Split(string(buf[:n]), "\n\n") {
			if pred(g) {
				return
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("gate never reached: %s", what)
}

func eodPumpParked(g string) bool {
	return strings.Contains(g, "terminal.(*WSConn).WriteText") && strings.Contains(g, "net.(*pipe).write")
}

// eodPastWait: the ServeHTTP goroutine has returned from cmd.Wait and is
// parked (lock, select or channel receive) — the shell is gone.
func eodPastWait(g string) bool {
	if !strings.Contains(g, "terminal.(*Handler).ServeHTTP") || strings.Contains(g, "os/exec.(*Cmd).Wait") {
		return false
	}
	first := strings.SplitN(g, "\n", 2)[0]
	return strings.Contains(first, "[semacquire") || strings.Contains(first, "[select") ||
		strings.Contains(first, "[chan receive") || strings.Contains(first, "[sync.Mutex.Lock")
}

func TestShellExitOutputReachesClientThatIsBehind(t *testing.T) {
	old := exitDrainGrace
	exitDrainGrace = time.Hour // the drain must end on the PTY's EIO, not the bound
	t.Cleanup(func() { exitDrainGrace = old })

	s := eodStart(t)
	eodWaitStack(t, "pump parked writing FIRST-CHUNK", eodPumpParked)
	s.release(t)
	eodWaitStack(t, "ServeHTTP past cmd.Wait", eodPastWait)
	if text := s.readAll(t); text != "FIRST-CHUNKFINAL-OUTPUT" {
		t.Fatalf("client received %q, want %q", text, "FIRST-CHUNKFINAL-OUTPUT")
	}
	select {
	case <-s.done:
	case <-time.After(10 * time.Second):
		t.Fatal("ServeHTTP did not return after the drain")
	}
}
