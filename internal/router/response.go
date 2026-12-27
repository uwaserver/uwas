package router

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

type ResponseWriter struct {
	http.ResponseWriter
	statusCode    int
	bytesWritten  int64
	headerWritten bool
	startTime     time.Time
	ttfb          time.Duration
	// BeforeHeader, when set, runs once just before the final status is
	// committed, so a rule that depends on headers a handler sets later (the
	// Content-Type) can still add its own.
	BeforeHeader func(h http.Header, code int)
}

var responseWriterPool = sync.Pool{
	New: func() any { return &ResponseWriter{} },
}

// NewResponseWriter returns a pooled *ResponseWriter wrapping w. The wrapper
// is returned to the pool by ReleaseContext (or ReleaseResponseWriter for
// callers obtaining one outside the request lifecycle).
func NewResponseWriter(w http.ResponseWriter) *ResponseWriter {
	rw := responseWriterPool.Get().(*ResponseWriter)
	*rw = ResponseWriter{
		ResponseWriter: w,
		statusCode:     http.StatusOK,
		startTime:      time.Now(),
	}
	return rw
}

// ReleaseResponseWriter returns rw to the pool. After this call rw must not
// be used.
func ReleaseResponseWriter(rw *ResponseWriter) {
	if rw == nil {
		return
	}
	rw.ResponseWriter = nil
	responseWriterPool.Put(rw)
}

func (w *ResponseWriter) WriteHeader(code int) {
	if w.headerWritten {
		return
	}
	// Informational responses do not commit the final status; 101 switches
	// protocols and is treated as final, matching net/http.
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	if w.BeforeHeader != nil {
		fn := w.BeforeHeader
		w.BeforeHeader = nil
		fn(w.ResponseWriter.Header(), code)
	}
	w.statusCode = code
	w.headerWritten = true
	w.ttfb = time.Since(w.startTime)
	w.ResponseWriter.WriteHeader(code)
}

func (w *ResponseWriter) Write(b []byte) (int, error) {
	if !w.headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytesWritten += int64(n)
	return n, err
}

func (w *ResponseWriter) StatusCode() int     { return w.statusCode }
func (w *ResponseWriter) BytesWritten() int64 { return w.bytesWritten }
func (w *ResponseWriter) TTFB() time.Duration { return w.ttfb }

// CanHijack reports whether the underlying writer offers Hijack at all.
func (w *ResponseWriter) CanHijack() bool {
	_, ok := w.ResponseWriter.(http.Hijacker)
	return ok
}

// Hijack support for WebSocket proxy.
func (w *ResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		conn, buf, err := hj.Hijack()
		if err == nil && !w.headerWritten {
			// The response is written to the connection from here on: record the
			// protocol switch, which counted as an ordinary 200 (F73192).
			if fn := w.BeforeHeader; fn != nil {
				w.BeforeHeader = nil
				fn(w.ResponseWriter.Header(), http.StatusSwitchingProtocols)
			}
			w.statusCode = http.StatusSwitchingProtocols
			w.headerWritten = true
			w.ttfb = time.Since(w.startTime)
		}
		return conn, buf, err
	}
	return nil, nil, fmt.Errorf("hijack not supported")
}

// Flush support for streaming responses.
func (w *ResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		if !w.headerWritten {
			w.WriteHeader(http.StatusOK)
		}
		f.Flush()
	}
}

// Unwrap returns the underlying ResponseWriter (for http.ResponseController).
func (w *ResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Error writes an error response.
func (w *ResponseWriter) Error(code int, msg string) {
	if w.headerWritten {
		// Headers already sent — cannot change status code, just log
		return
	}
	http.Error(w, msg, code)
}
