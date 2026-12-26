package server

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

	"github.com/uwaserver/uwas/internal/config"
)

// F72983: a location proxy_pass forwards the client's "TE: trailers" but dropped
// the trailers the upstream answered with, gRPC's grpc-status among them.
func TestLocationProxyForwardsTrailers(t *testing.T) {
	// A raw upstream: one announced trailer, one that is not, and names that
	// must not travel in a trailer.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if _, err := http.ReadRequest(bufio.NewReader(c)); err != nil {
					return
				}
				io.WriteString(c, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nTrailer: Grpc-Status\r\nConnection: close\r\n\r\n"+
					"4\r\ndata\r\n0\r\nGrpc-Status: 7\r\nGrpc-Message: no\r\nConnection: X-Hop\r\nX-Hop: 1\r\nKeep-Alive: x\r\nContent-Type: a/b\r\nCache-Control: public\r\n\r\n")
			}()
		}
	}()
	s := auditServer(t, config.Domain{Host: "t.test", Root: t.TempDir(), Type: "static", SSL: config.SSLConfig{Mode: "off"},
		Locations: []config.LocationConfig{{Match: "/loc/", ProxyPass: "http://" + ln.Addr().String()}},
		Proxy:     config.ProxyConfig{AllowPrivateUpstreams: true}}, false)
	front := httptest.NewServer(s.handler)
	defer front.Close()
	c, err := net.Dial("tcp", front.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprint(c, "GET /loc/x HTTP/1.1\r\nHost: t.test\r\nUser-Agent: uwas-test\r\nTE: trailers\r\nConnection: close, TE\r\n\r\n")
	raw, _ := io.ReadAll(c)
	head, rest, _ := strings.Cut(string(raw), "\r\n\r\n")
	body, tail, ok := strings.Cut(rest, "\r\n0\r\n")
	if !ok || !strings.HasPrefix(head, "HTTP/1.1 200") || body != "4\r\ndata" {
		t.Fatalf("control: %q", raw)
	}
	t.Log("CONTROL OK")
	lines := strings.Split(strings.TrimSpace(tail), "\r\n")
	sort.Strings(lines)
	auditVerdict(t, "F72983", "Grpc-Message: no|Grpc-Status: 7", strings.Join(lines, "|"))
	if strings.Contains(strings.ToLower(head), "grpc") {
		t.Errorf("trailer repeated in the header: %q", head)
	}
}
