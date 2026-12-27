package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// F73199: the read timeout measures how long the upstream is silent, but it
// kept running while a write waited for the client. A visitor who paused a
// video or download for longer than proxy.timeouts.read had it cut off.
func TestReadTimeoutIgnoresAPausedClient(t *testing.T) {
	const size = 48 << 20 // more than the socket buffers take
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "50331648")
		buf := make([]byte, 1<<20)
		for i := 0; i < size>>20; i++ {
			if _, err := w.Write(buf); err != nil {
				return
			}
		}
	}))
	defer upstream.Close()
	front := serveWithReadTimeout(t, upstream, 300*time.Millisecond)
	fetch := func(pause time.Duration) int64 {
		resp, err := http.Get(front.URL + "/video")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		time.Sleep(pause)
		n, _ := io.Copy(io.Discard, resp.Body)
		return n
	}
	if n := fetch(0); n != size {
		t.Fatalf("control: %d bytes, want %d", n, size)
	}
	t.Log("CONTROL OK")
	got := fetch(1200 * time.Millisecond)
	t.Logf("EXPECTED: %d\nACTUAL: %d", size, got)
	if got != size {
		t.Fatal("F73199: PROBLEM CONFIRMED")
	}
	t.Log("F73199: PROBLEM NOT REPRODUCED")
}
