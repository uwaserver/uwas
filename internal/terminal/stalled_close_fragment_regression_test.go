package terminal

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func dialTestWS(t *testing.T, srvURL string) net.Conn {
	t.Helper()
	host := srvURL[len("http://"):]
	c, err := net.DialTimeout("tcp", host, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf("GET /ws HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", host, host)
	if _, err := c.Write([]byte(req)); err != nil {
		c.Close()
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			c.Close()
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	return c
}

// F72718: ReadMessage must not deadlock in writeClose when WriteText is stalled
// holding wmu on a non-reading client.
func TestWSConnReadMessageStalledClientCloseDoesNotDeadlock(t *testing.T) {
	h := &Handler{}
	readDone := make(chan error, 1)
	floodStarted := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := h.UpgradeWebSocket(w, r)
		if err != nil {
			readDone <- err
			return
		}
		defer ws.Close()
		go func() {
			chunk := bytes.Repeat([]byte("A"), 32*1024)
			for i := 0; i < 512; i++ {
				if i == 2 {
					close(floodStarted)
				}
				if err := ws.WriteText(chunk); err != nil {
					return
				}
			}
		}()
		_, err = ws.ReadMessage()
		readDone <- err
	}))
	defer srv.Close()

	c := dialTestWS(t, srv.URL)
	defer c.Close()
	<-floodStarted
	_, _ = c.Write([]byte{0x88, 0x80, 0, 0, 0, 0})

	select {
	case err := <-readDone:
		if err != io.EOF {
			t.Fatalf("ReadMessage err = %v, want io.EOF", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("ReadMessage deadlocked on stalled client Close frame")
	}
}

// F72719: ReadMessage must reassemble fragmented RFC 6455 frames including
// interleaved Ping control frames.
func TestWSConnReadMessageReassemblesFragmentedFrames(t *testing.T) {
	h := &Handler{}
	gotCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := h.UpgradeWebSocket(w, r)
		if err != nil {
			return
		}
		defer ws.Close()
		msg, err := ws.ReadMessage()
		if err == nil {
			gotCh <- string(msg)
		}
	}))
	defer srv.Close()

	c := dialTestWS(t, srv.URL)
	defer c.Close()

	writeFrame := func(fin bool, opcode byte, payload []byte) {
		b0 := opcode
		if fin {
			b0 |= 0x80
		}
		f := append([]byte{b0, 0x80 | byte(len(payload)), 0, 0, 0, 0}, payload...)
		_, _ = c.Write(f)
	}
	writeFrame(false, 0x1, []byte(`{"type":"resize",`))
	writeFrame(true, 0x9, []byte("hi")) // interleaved ping
	writeFrame(true, 0x0, []byte(`"cols":120,"rows":40}`))

	select {
	case got := <-gotCh:
		const want = `{"type":"resize","cols":120,"rows":40}`
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for reassembled frame")
	}
}
