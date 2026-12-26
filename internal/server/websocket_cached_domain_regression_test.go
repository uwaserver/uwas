package server

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// F72985: on a proxied domain with the page cache on, every request was served
// through the cache's capture, which cannot hand over the connection, so each
// WebSocket handshake was answered 500.
func TestWebSocketWorksOnCachedDomain(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			fmt.Fprint(w, "page")
			return
		}
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		fmt.Fprint(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\nHELLO\n")
	}))
	t.Cleanup(origin.Close)
	shake := func(cacheOn, esi bool) string {
		s := auditServer(t, config.Domain{Host: "ws.test", Root: t.TempDir(), Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
			Cache: config.DomainCache{Enabled: cacheOn, TTL: 60, ESI: esi},
			Proxy: config.ProxyConfig{WebSocket: true, AllowPrivateUpstreams: true, Upstreams: []config.Upstream{{Address: origin.URL, Weight: 1}}}}, cacheOn)
		front := httptest.NewServer(s.handler)
		defer front.Close()
		c, err := net.Dial("tcp", front.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprint(c, "GET /ws HTTP/1.1\r\nHost: ws.test\r\nUser-Agent: uwas-test\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
			"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
		br := bufio.NewReader(c)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			return err.Error()
		}
		line := ""
		if resp.StatusCode == http.StatusSwitchingProtocols {
			line, _ = br.ReadString('\n')
		}
		return fmt.Sprintf("%d %s", resp.StatusCode, strings.TrimSpace(line))
	}
	if got := shake(false, false); got != "101 HELLO" {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	auditVerdict(t, "F72985", "101 HELLO | 101 HELLO", shake(true, false)+" | "+shake(true, true))
}
