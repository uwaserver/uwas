package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/router"
)

// F72959: an upload the client broke, or one over the site's size limit, was
// answered 502 and counted against the backend. The caller feeds 5xx answers to
// the circuit breaker, so a few such uploads took a healthy site offline.
func TestClientUploadErrorIsNotAnUpstreamFailure(t *testing.T) {
	const chunked = "Transfer-Encoding: chunked\r\n\r\n"
	for _, tc := range []struct {
		name, method, rest string
		limit              int64
		upstreamDies       bool
		want               int
		fails              int64
	}{
		{"control: complete chunked", "POST", chunked + "5\r\nhello\r\n0\r\n\r\n", 0, false, 200, 0},
		{"control: chunked under the limit", "POST", chunked + "5\r\nhello\r\n0\r\n\r\n", 5, false, 200, 0},
		{"control: upstream dies during a good upload", "POST", chunked + "5\r\nhello\r\n0\r\n\r\n", 0, true, 502, 1},
		{"chunked over the limit", "POST", chunked + "5\r\nhello\r\n0\r\n\r\n", 4, false, 413, 0},
		{"malformed chunk", "POST", chunked + "5\r\nhello\r\nZZ\r\n", 0, false, 400, 0},
		{"chunked cut off", "POST", chunked + "5\r\nhel", 0, false, 400, 0},
		{"sized cut off", "PUT", "Content-Length: 10\r\n\r\nhel", 0, false, 400, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, err := io.Copy(io.Discard, r.Body)
				if tc.upstreamDies || err != nil {
					panic(http.ErrAbortHandler)
				}
			}))
			defer upstream.Close()
			pool := NewUpstreamPool([]UpstreamConfig{{Address: upstream.URL}})
			h := New(newTestLogger())
			status := make(chan int, 1)
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.limit > 0 {
					r.Body = http.MaxBytesReader(w, r.Body, tc.limit)
				}
				ctx := router.AcquireContext(w, r)
				h.Serve(ctx, newTestDomain(), pool, firstBackend{})
				status <- ctx.Response.StatusCode()
			}))
			defer front.Close()

			c, err := net.Dial("tcp", strings.TrimPrefix(front.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			fmt.Fprintf(c, "%s / HTTP/1.1\r\nHost: test.com\r\n%s", tc.method, tc.rest)
			if strings.HasSuffix(tc.name, "cut off") {
				_ = c.(*net.TCPConn).CloseWrite()
			}
			_, _ = bufio.NewReader(c).ReadString('\n')

			select {
			case got := <-status:
				if fails := pool.All()[0].TotalFails.Load(); got != tc.want || fails != tc.fails {
					t.Errorf("EXPECTED: status %d, backend failures %d; ACTUAL: status %d, backend failures %d", tc.want, tc.fails, got, fails)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("proxy did not finish")
			}
		})
	}
}
