package server

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"
)

// maxCacheableBody is the maximum response body size (10 MB) that will be
// captured for caching. Responses exceeding this limit are still sent to
// the client but are not stored in the cache.
const maxCacheableBody = 10 * 1024 * 1024

// responseCapture wraps an http.ResponseWriter to record the status code,
// headers, and body so the response can be stored in the cache after the
// handler returns.
type responseCapture struct {
	http.ResponseWriter
	statusCode int
	headers    http.Header
	body       bytes.Buffer
	written    bool
	overflow   bool // true if body exceeded maxCacheableBody
	// upstreamEncoded is captured before the outer compression middleware can
	// add its own Content-Encoding. Cache entries contain canonical plaintext;
	// storing an upstream-encoded body as though it were plaintext makes a
	// later cache hit compress those bytes again.
	upstreamEncoded bool
	// cacheControl, when set, replaces whatever Cache-Control the handler
	// wrote. A cache rule's cache_control was set on the response before the
	// handler ran, and a proxy copies the upstream's headers over it, so for
	// proxied domains the rule never reached the client. Error responses keep
	// the handler's header, as stampCacheControl does.
	cacheControl string
	// hold asks for an HTML answer to be kept back instead of sent, for its ESI
	// tags to be assembled; held is set once one is. holdOnly marks a capture
	// that serves nothing else, so other answers are not copied (F72979).
	hold, held, holdOnly bool
}

func newResponseCapture(w http.ResponseWriter) *responseCapture {
	return &responseCapture{
		ResponseWriter: w,
		statusCode:     http.StatusOK,
		headers:        make(http.Header),
	}
}

func (rc *responseCapture) WriteHeader(code int) {
	if rc.written {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		rc.ResponseWriter.WriteHeader(code)
		return
	}
	rc.statusCode = code
	rc.written = true
	if rc.cacheControl != "" && code < 400 {
		rc.Header().Set("Cache-Control", rc.cacheControl)
	}
	rc.upstreamEncoded = rc.Header().Get("Content-Encoding") != ""
	// A body that declares itself larger than the cache takes is never stored,
	// so it is not copied for it either. Without this every request for a large
	// download buffered up to the limit, and grew and dropped that buffer, before
	// finding out (F14705).
	if n, err := strconv.ParseInt(rc.Header().Get("Content-Length"), 10, 64); err == nil && n > maxCacheableBody {
		rc.overflow = true
	}
	rc.held = rc.hold && !rc.overflow && !rc.upstreamEncoded &&
		code != http.StatusSwitchingProtocols && code != http.StatusPartialContent &&
		strings.Contains(rc.Header().Get("Content-Type"), "text/html")
	if rc.held {
		return
	}
	if rc.holdOnly {
		rc.overflow = true
	}
	rc.ResponseWriter.WriteHeader(code)
}

func (rc *responseCapture) Write(b []byte) (int, error) {
	if !rc.written {
		rc.WriteHeader(http.StatusOK)
	}
	if !rc.overflow {
		if rc.body.Len()+len(b) > maxCacheableBody {
			rc.overflow = true
			if rc.held { // too large to assemble: send it as it is
				rc.held = false
				rc.ResponseWriter.WriteHeader(rc.statusCode)
				if _, err := rc.ResponseWriter.Write(rc.body.Bytes()); err != nil {
					return 0, err
				}
			}
			rc.body = bytes.Buffer{}
		} else {
			rc.body.Write(b)
		}
	}
	if rc.held {
		return len(b), nil
	}
	return rc.ResponseWriter.Write(b)
}

// Flush preserves streaming semantics while the cache capture is installed
// beneath router.ResponseWriter. Without it, that wrapper's http.Flusher
// check stopped at responseCapture and silently swallowed SSE/proxy flushes.
func (rc *responseCapture) Flush() {
	if !rc.written {
		rc.WriteHeader(http.StatusOK)
	}
	if rc.held {
		return
	}
	_ = http.NewResponseController(rc.ResponseWriter).Flush()
}

func (rc *responseCapture) Header() http.Header {
	return rc.ResponseWriter.Header()
}

// capturedHeaders snapshots the current response headers. Call after the
// handler has finished writing so all headers are present.
func (rc *responseCapture) capturedHeaders() http.Header {
	return rc.ResponseWriter.Header().Clone()
}
