package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/metrics"
)

// F73713: cache_purge with a tag answered "purged" although Redis had refused,
// and the pages went on being served from there.
func TestCachePurgeTagReportsRedisFailure(t *testing.T) {
	purge := func(redisReply string) error {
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
				go answerRedis(c, redisReply)
			}
		}()
		log := logger.New("error", "text")
		rc, err := cache.NewRedisCache(config.RedisConfig{Enabled: true, Addr: ln.Addr().String()}, log)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { rc.Close() })
		eng := cache.NewEngine(context.Background(), 1<<20, "", 0, log)
		eng.SetRedis(rc)
		s := New(&config.Config{}, log, metrics.New())
		s.SetCache(eng)
		_, err = s.CallTool("cache_purge", json.RawMessage(`{"tag":"site:a.test"}`))
		return err
	}
	if err := purge("*0\r\n"); err != nil {
		t.Fatalf("control: %v", err)
	}
	if err := purge("-ERR out of order\r\n"); err == nil || !strings.Contains(err.Error(), "not fully purged") {
		t.Errorf("Redis failed, the tool said: %v", err)
	}
}

// answerRedis answers the connection set-up and gives reply to all else.
func answerRedis(c net.Conn, reply string) {
	defer c.Close()
	r := bufio.NewReader(c)
	for {
		head, err := r.ReadString('\n')
		if err != nil {
			return
		}
		n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(head, "*")))
		var args []string
		for range 2 * n {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			args = append(args, strings.ToUpper(strings.TrimSpace(line)))
		}
		out := reply
		if len(args) > 1 && args[1] == "PING" {
			out = "+PONG\r\n"
		}
		if _, err := c.Write([]byte(out)); err != nil {
			return
		}
	}
}
