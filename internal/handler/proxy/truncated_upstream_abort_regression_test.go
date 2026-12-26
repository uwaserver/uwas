package proxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/router"
)

// F72879: an upstream that broke off in the middle of a chunked body had its
// partial response ended as a complete one, which clients accept and the page
// cache stores. The client must see a failed transfer instead.
func TestTruncatedUpstreamBodyAbortsResponse(t *testing.T) {
	const chunked = "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n"
	const sized = "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhello"
	for _, tc := range []struct {
		name, response string
		buffered, esi  bool
		wantErr        bool
	}{
		{"complete chunked", chunked + "0\r\n\r\n", false, false, false},
		{"empty chunked", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n", false, false, false},
		{"complete until close", "HTTP/1.0 200 OK\r\n\r\nhello", false, false, false},
		{"truncated chunked", chunked, false, false, true},
		{"truncated sized", sized, false, false, true},
		{"truncated sized, buffered", sized, true, false, true},
		// An ESI fragment is fetched inside its page's request, which must
		// survive a broken fragment.
		{"truncated ESI fragment", chunked, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				_, _ = c.Read(make([]byte, 4096))
				_, _ = io.WriteString(c, tc.response)
			}()

			pool := NewUpstreamPool([]UpstreamConfig{{Address: ln.Addr().String()}})
			d := newTestDomain()
			d.Proxy.BufferResponse = tc.buffered
			h := New(newTestLogger())
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.esi {
					r.Header.Set("X-ESI-Subrequest", "true")
				}
				h.Serve(router.AcquireContext(w, r), d, pool, firstBackend{})
			}))
			defer front.Close()

			resp, err := http.Get(front.URL)
			if err == nil {
				_, err = io.ReadAll(resp.Body)
				resp.Body.Close()
			}
			if (err != nil) != tc.wantErr {
				t.Errorf("client error = %v, want an error: %v", err, tc.wantErr)
			}
			if n := pool.All()[0].ActiveConns.Load(); n != 0 {
				t.Errorf("ActiveConns = %d after the response, want 0", n)
			}
		})
	}
}

// leavingClient is a response writer whose client goes away after the first
// write: gone runs then, and later writes fail if fail is set.
type leavingClient struct {
	*httptest.ResponseRecorder
	gone  func()
	fail  bool
	wrote bool
}

func (c *leavingClient) Write(p []byte) (int, error) {
	if c.wrote && c.fail {
		return 0, io.ErrClosedPipe
	}
	n, err := c.ResponseRecorder.Write(p)
	if !c.wrote {
		c.wrote = true
		c.gone()
	}
	return n, err
}

// A visitor who closes the page halfway leaves the server with half a body; it
// must not be stored for the next visitors. The server decides that from the
// headers it finds once the handler has returned.
func TestIncompleteResponseIsNotCacheable(t *testing.T) {
	for _, tc := range []struct {
		name          string
		cancel, write bool
		want          bool
	}{
		{"complete", false, false, true},
		{"client disconnects", true, false, false},
		{"client write fails", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "first")
				w.(http.Flusher).Flush()
				if tc.cancel {
					<-r.Context().Done() // the proxy drops the upstream request
					return
				}
				_, _ = w.Write(make([]byte, 256<<10))
			}))
			defer upstream.Close()
			w := &leavingClient{ResponseRecorder: httptest.NewRecorder(), gone: func() {}, fail: tc.write}
			if tc.cancel {
				w.gone = cancel
			}
			req := httptest.NewRequest("GET", "/", nil).WithContext(cctx)
			rctx := router.AcquireContext(w, req)
			h := New(newTestLogger())
			h.Serve(rctx, newTestDomain(), NewUpstreamPool([]UpstreamConfig{{Address: upstream.URL}}), firstBackend{})
			if w.Code != 200 || !w.wrote {
				t.Fatalf("status %d, body started: %v; the response must break midway", w.Code, w.wrote)
			}
			if got := cache.IsCacheable(req, rctx.Response.StatusCode(), w.Header()); got != tc.want {
				t.Errorf("cacheable = %v, want %v (headers %v)", got, tc.want, w.Header())
			}
		})
	}
}

// Requests over HTTP/3 carry quic-go's server key instead of net/http's; the
// address key is common to both servers.
func TestAbortTruncatedCoversHTTP3(t *testing.T) {
	aborts := func(cctx context.Context) (aborted bool) {
		defer func() { aborted = recover() == http.ErrAbortHandler }()
		req := httptest.NewRequest("GET", "/", nil).WithContext(cctx)
		abortTruncated(router.AcquireContext(httptest.NewRecorder(), req))
		return false
	}
	if !aborts(context.WithValue(context.Background(), http.LocalAddrContextKey, &net.UDPAddr{})) {
		t.Error("a request from the HTTP/3 server was not aborted")
	}
	if aborts(context.Background()) {
		t.Error("a request outside a server was aborted")
	}
}
