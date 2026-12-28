package cache

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// F73331: with Redis unreachable every cache lookup dialled it again, one after
// the other: each uncached request waited for the 3 second dial timeout of
// itself and of all requests before it.
func TestF73331RedisOutageDoesNotDialPerLookup(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var up atomic.Bool
	var dials atomic.Int64
	up.Store(true)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dials.Add(1)
			go func() {
				defer c.Close()
				buf := make([]byte, 4096)
				for up.Load() {
					if _, err := c.Read(buf); err != nil || !up.Load() {
						return
					}
					io.WriteString(c, "$1\r\nv\r\n")
				}
			}()
		}
	}()
	c, err := newRespClient(config.RedisConfig{Addr: ln.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	if v, err := c.Get(ctx, "k"); err != nil || v != "v" || dials.Load() != 1 {
		t.Fatalf("control: %q %v, %d dials", v, err, dials.Load())
	}
	t.Log("CONTROL OK")

	up.Store(false)
	before := dials.Load()
	for i := 0; i < 20; i++ {
		if _, err := c.Get(ctx, "k"); err == nil {
			t.Fatal("GET succeeded without a server")
		}
		if err := c.Set(ctx, "k", "v", time.Minute); err == nil {
			t.Fatal("SET succeeded without a server")
		}
	}
	if n := dials.Load() - before; n > 2 {
		t.Errorf("PROBLEM CONFIRMED EXPECTED: at most 2 connection attempts for 40 cache operations ACTUAL: %d", n)
	}
	// A purge is always tried: an entry it leaves behind would be served later.
	before = dials.Load()
	if err := c.Del(ctx, "k"); err == nil || dials.Load() == before {
		t.Errorf("purge during the outage: err=%v, dials=%d", err, dials.Load()-before)
	}
}
