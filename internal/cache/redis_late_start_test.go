package cache

import (
	"net"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// Redis that comes up after UWAS was not used until the next restart.
func TestRedisStartedAfterUWASIsUsed(t *testing.T) {
	old := redisRetryDelay
	redisRetryDelay = time.Millisecond
	defer func() { redisRetryDelay = old }()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	rc, err := NewRedisCache(config.RedisConfig{Enabled: true, Addr: addr}, testLogger())
	if err == nil || rc == nil {
		t.Fatalf("Redis down: cache=%v err=%v, want both", rc, err)
	}
	if l, err = net.Listen("tcp", addr); err != nil {
		t.Skip("port taken meanwhile: ", err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 64<<10)
				for {
					if _, err := c.Read(buf); err != nil {
						return
					}
					_, _ = c.Write([]byte("+OK\r\n"))
				}
			}()
		}
	}()
	time.Sleep(5 * time.Millisecond)
	if err := rc.Set("k", &CachedResponse{StatusCode: 200, Created: time.Now(), TTL: time.Minute}, time.Minute); err != nil {
		t.Errorf("Redis is up, store: %v", err)
	}
}
