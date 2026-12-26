package cache

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F72870: when the retry on a fresh connection failed too, that connection was
// kept with the rest of the reply unread, and the next GET took it for its own:
// one URL's cached page was served for another.
func TestRespClientDropsConnectionAfterFailedRetry(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for n := 1; ; n++ {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(n int, c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					var key string
					for i := 0; i < 5; i++ { // *2 $3 GET $n key
						if key, err = r.ReadString('\n'); err != nil {
							return
						}
					}
					if n <= 2 { // a reply that loses framing, then one more
						io.WriteString(c, "?\r\n$7\r\nfor /a!\r\n")
						continue
					}
					io.WriteString(c, "$2\r\n"+key)
				}
			}(n, c)
		}
	}()

	c, err := newRespClient(config.RedisConfig{Addr: ln.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got, err := c.Get(context.Background(), "/a"); err == nil {
		t.Fatalf("GET /a = %q, want an error", got)
	}
	if got, err := c.Get(context.Background(), "/b"); err != nil || got != "/b" {
		t.Fatalf("GET /b = %q, %v; want its own value", got, err)
	}
}
