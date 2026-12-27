package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/router"
)

// F73196: a WebSocket handshake sent to a backend that refused the connection
// was answered 502 although another backend was healthy; ordinary requests move
// on to the next one.
func TestWebSocketFailsOverToNextBackend(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		fmt.Fprint(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
	}))
	defer good.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + ln.Addr().String()
	ln.Close()
	shake := func(addrs ...string) int {
		d := newTestDomain()
		d.Proxy.WebSocket = true
		d.Proxy.AllowPrivateUpstreams = true
		var ups []UpstreamConfig
		for _, a := range addrs {
			ups = append(ups, UpstreamConfig{Address: a})
		}
		pool, h := NewUpstreamPool(ups), New(newTestLogger())
		front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.Serve(router.AcquireContext(w, r), d, pool, firstBackend{})
		}))
		defer front.Close()
		c, err := net.Dial("tcp", front.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		io.WriteString(c, "GET /ws HTTP/1.1\r\nHost: test.com\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode
	}
	if a, b := shake(good.URL), shake(dead); a != 101 || b != 502 {
		t.Fatalf("control: live backend %d, dead backend alone %d", a, b)
	}
	t.Log("CONTROL OK")
	got := shake(dead, good.URL)
	t.Logf("EXPECTED: 101\nACTUAL: %d", got)
	if got != 101 {
		t.Fatal("F73196: PROBLEM CONFIRMED")
	}
	t.Log("F73196: PROBLEM NOT REPRODUCED")
}
