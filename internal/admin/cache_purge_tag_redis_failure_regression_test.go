package admin

import (
	"bufio"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
)

// F73531: with Redis unable to answer, "Purge Domain" said "purged" while the
// pages stayed in Redis and were served again.
func TestCachePurgeByHostReportsRedisFailure(t *testing.T) {
	s := purgeTestServer(t, "one.test")
	purge := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/cache/purge", strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	if code, body := purge(`{"host":"absent.test"}`); code != 200 {
		t.Fatalf("control: %d %s", code, body)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		for r := bufio.NewReader(c); ; {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(line, "*") {
				c.Write([]byte("-LOADING Redis is loading the dataset in memory\r\n"))
			}
		}
	}()
	rc, err := cache.NewRedisCache(config.RedisConfig{Enabled: true, Addr: l.Addr().String()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	s.cache.SetRedis(rc)
	for _, body := range []string{`{"host":"one.test"}`, `{"tag":"blog"}`, `{}`} {
		if code, got := purge(body); code != 500 || !strings.Contains(got, "not fully purged") {
			t.Errorf("%s: %d %s, want 500 naming the failure", body, code, got)
		}
	}
}
