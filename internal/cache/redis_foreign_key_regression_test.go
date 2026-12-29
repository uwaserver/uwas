package cache

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// foreignKeyRedis serves two cached pages of a.test and, listed before them, a
// key of another program: a list, which Redis refuses to GET. broken makes
// every GET fail as a server that is still loading its data does.
func foreignKeyRedis(t *testing.T, broken bool) (*RedisCache, chan []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	deleted := make(chan []string, 4)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for {
			args, err := readArrayCmd(r)
			if err != nil {
				return
			}
			reply := "+OK\r\n"
			switch {
			case args[0] == "KEYS":
				reply = "*3\r\n$7\r\nw:queue\r\n$3\r\nw:1\r\n$3\r\nw:2\r\n"
			case args[0] == "GET" && broken:
				reply = "-LOADING Redis is loading the dataset in memory\r\n"
			case args[0] == "GET" && args[1] == "w:queue":
				reply = "-WRONGTYPE Operation against a key holding the wrong kind of value\r\n"
			case args[0] == "GET":
				reply = "$24\r\n{\"Tags\":[\"site:a.test\"]}\r\n"
			case args[0] == "DEL":
				deleted <- args[1:]
				reply = ":2\r\n"
			}
			if _, err := c.Write([]byte(reply)); err != nil {
				return
			}
		}
	}()
	rc, err := NewRedisCache(config.RedisConfig{Enabled: true, Addr: l.Addr().String(), Prefix: "w"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rc.Close() })
	return rc, deleted
}

// F73530: one key of another type under the prefix ended a purge by tag, and
// the purged pages went on being served from Redis.
func TestRedisPurgeByTagPassesForeignKeys(t *testing.T) {
	rc, deleted := foreignKeyRedis(t, false)
	if err := rc.PurgeByTag("site:a.test"); err != nil {
		t.Errorf("purge ended with %v", err)
	}
	select {
	case got := <-deleted:
		if strings.Join(got, " ") != "w:1 w:2" {
			t.Errorf("deleted %v, want both pages only", got)
		}
	default:
		t.Error("the cached pages were not deleted")
	}
}

// F73531: a purge by tag that Redis failed was reported as done.
func TestPurgeTagsReportsRedisFailure(t *testing.T) {
	e := NewEngine(context.Background(), 1<<20, "", 0, logger.New("error", "text"))
	e.SetByKey("k", &CachedResponse{StatusCode: 200, Created: time.Now(), TTL: time.Minute, Headers: http.Header{}, Tags: []string{"site:a.test"}})
	if n, err := e.PurgeTags("nothing"); n != 0 || err != nil {
		t.Fatalf("control: %d %v", n, err)
	}
	rc, _ := foreignKeyRedis(t, true)
	e.SetRedis(rc)
	n, err := e.PurgeTags("site:a.test")
	if n != 1 || err == nil || !strings.Contains(err.Error(), "redis cache") {
		t.Errorf("got %d, %v; want the memory entry gone and the Redis error", n, err)
	}
}
