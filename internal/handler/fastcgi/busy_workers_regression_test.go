package fastcgi

import (
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
	"github.com/uwaserver/uwas/pkg/fastcgi"
)

// oneWorkerFPM answers like php-fpm with pm.max_children = 1: the worker stays
// with a connection until it is closed, by itself when the request does not ask
// to keep it. It takes the first connection once a second one is waiting.
func oneWorkerFPM(t *testing.T, waitFor int) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	waiting := make(chan net.Conn, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				close(waiting)
				return
			}
			waiting <- c
		}
	}()
	serve := func(c net.Conn) {
		defer c.Close()
		keep := false
		for {
			rec, err := fastcgi.ReadRecord(c)
			if err != nil {
				return
			}
			switch {
			case rec.Type == fastcgi.TypeBeginRequest:
				keep = rec.Content[2]&fastcgi.FlagKeepConn != 0
			case rec.Type == fastcgi.TypeStdin && len(rec.Content) == 0:
				_ = fastcgi.WriteRecord(c, fastcgi.TypeStdout, rec.RequestID, []byte("Content-Type: text/plain\r\n\r\nok"))
				_ = fastcgi.WriteRecord(c, fastcgi.TypeEndRequest, rec.RequestID, make([]byte, 8))
				if !keep {
					return
				}
			}
		}
	}
	go func() {
		var first []net.Conn
		for len(first) < waitFor {
			c, ok := <-waiting
			if !ok {
				return
			}
			first = append(first, c)
		}
		for _, c := range first {
			serve(c)
		}
		for c := range waiting {
			serve(c)
		}
	}()
	return ln.Addr().String()
}

// F73850: answered requests left their connection open and idle, which holds the
// php-fpm worker. Requests waiting for a worker on connections of their own then
// hung until the idle one expired, 30 seconds later: with the default five
// workers, 10 of 20 parallel requests to a one second script failed.
func TestRequestsBeyondTheWorkersAreServed(t *testing.T) {
	const requests = 3
	addr := oneWorkerFPM(t, requests)
	h := New(logger.New("error", "text"))
	domain := &config.Domain{Host: "php.test", Root: "/var/www", Type: "php", PHP: config.PHPConfig{FPMAddress: addr, IndexFiles: []string{"index.php"}}}
	codes := make(chan int, requests)
	for range requests {
		go func() {
			rec := httptest.NewRecorder()
			ctx := router.AcquireContext(rec, httptest.NewRequest("GET", "/a.php", nil))
			defer router.ReleaseContext(ctx)
			ctx.DocumentRoot, ctx.ResolvedPath, ctx.OriginalURI = "/var/www", "/var/www/a.php", "/a.php"
			h.Serve(ctx, domain)
			codes <- rec.Code
		}()
	}
	timeout := time.After(10 * time.Second)
	for i := range requests {
		select {
		case code := <-codes:
			if code != 200 {
				t.Fatalf("request %d: status %d", i+1, code)
			}
		case <-timeout:
			t.Fatalf("%d of %d requests answered: an idle connection holds the only worker", i, requests)
		}
	}
}
