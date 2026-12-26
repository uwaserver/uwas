package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/router"
)

// F73022: the domain proxy forwarded every upstream trailer, hop-by-hop fields
// and names RFC 9110 section 6.5.1 forbids in a trailer included. Location
// proxies already leave them out (F72983).
func TestProxyForwardsOnlyValidTrailers(t *testing.T) {
	for _, buffered := range []bool{false, true} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			if _, err := http.ReadRequest(bufio.NewReader(c)); err != nil {
				return
			}
			io.WriteString(c, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nTrailer: Grpc-Status\r\n\r\n"+
				"4\r\ndata\r\n0\r\nGrpc-Status: 7\r\nGrpc-Message: no\r\nConnection: X-Hop\r\nX-Hop: 1\r\nKeep-Alive: x\r\nContent-Type: a/b\r\nCache-Control: public\r\nSet-Cookie: a=b\r\n\r\n")
		}()
		pool := NewUpstreamPool([]UpstreamConfig{{Address: ln.Addr().String()}})
		d := newTestDomain()
		d.Proxy.BufferResponse = buffered
		h := New(newTestLogger())
		front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.Serve(router.AcquireContext(w, r), d, pool, firstBackend{})
		}))
		c, err := net.Dial("tcp", front.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprint(c, "GET / HTTP/1.1\r\nHost: test.com\r\nTE: trailers\r\nConnection: close, TE\r\n\r\n")
		raw, _ := io.ReadAll(c)
		c.Close()
		front.Close()
		ln.Close()
		_, rest, _ := strings.Cut(string(raw), "\r\n\r\n")
		body, tail, ok := strings.Cut(rest, "\r\n0\r\n")
		if !ok || body != "4\r\ndata" {
			t.Fatalf("control (buffered=%v): %q", buffered, raw)
		}
		t.Log("CONTROL OK")
		lines := strings.Split(strings.TrimSpace(tail), "\r\n")
		sort.Strings(lines)
		const want = "Grpc-Message: no|Grpc-Status: 7"
		got := strings.Join(lines, "|")
		t.Logf("EXPECTED: %s\nACTUAL: %s", want, got)
		if got != want {
			t.Errorf("PROBLEM CONFIRMED (buffered=%v)", buffered)
		}
	}
}
