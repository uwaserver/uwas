package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
)

// gzipPool reuses gzip.Writer instances. This is safe because gzip.Writer.Reset
// reinitializes all internal state (including the compressor, hasher, and
// buffered data) before any new writes, so a previously-used writer returned
// to the pool cannot leak data from an earlier response.
var gzipPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
		return w
	},
}

// brotliPool reuses brotli.Writer instances. Like gzip.Writer, brotli.Writer.Reset
// reinitializes internal state before new writes, making pooling safe.
var brotliPool = sync.Pool{
	New: func() any {
		return brotli.NewWriterLevel(io.Discard, brotli.DefaultCompression)
	},
}

// compressible content types (prefix match)
var compressibleTypes = []string{
	"text/",
	"application/json",
	"application/javascript",
	"application/xml",
	"application/xhtml+xml",
	"application/rss+xml",
	"application/atom+xml",
	"application/manifest+json",
	"image/svg+xml",
}

// encodingType represents the compression encoding to use.
type encodingType int

const (
	encodingNone   encodingType = iota
	encodingBrotli              // br
	encodingGzip                // gzip
)

// selectEncoding inspects the Accept-Encoding header and returns the best
// supported encoding. Brotli is preferred over gzip when both are present.
func selectEncoding(acceptEncoding string) encodingType {
	br, gzip := encodingAcceptedQuality(acceptEncoding, "br"), encodingAcceptedQuality(acceptEncoding, "gzip")
	if br > 0 && br >= gzip {
		return encodingBrotli
	}
	if gzip > 0 {
		return encodingGzip
	}
	return encodingNone
}

// encodingAccepted reports whether the client accepts the given content-coding
// at all. A q-value of 0 is an explicit refusal ("do not send me this"), so
// such a coding is never selected: RFC 9110 §12.5.3 defines q=0 as
// "not acceptable to the user agent". The static handler's acceptsEncoding
// already enforced this for pre-compressed files; without it here a client
// sending "gzip;q=0" was served a gzip body it had just refused.
func encodingAccepted(header, coding string) bool { return encodingAcceptedQuality(header, coding) > 0 }

func encodingAcceptedQuality(header, coding string) float64 {
	wildcard := 0.0
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name := part
		q := 1.0
		if i := strings.IndexByte(part, ';'); i != -1 {
			name = strings.TrimSpace(part[:i])
			for _, p := range strings.Split(part[i+1:], ";") {
				p = strings.TrimSpace(p)
				// The "q" parameter name is case-insensitive (RFC 9110 §12.4.2).
				if len(p) >= 2 && (p[0] == 'q' || p[0] == 'Q') && p[1] == '=' {
					if f, err := strconv.ParseFloat(strings.TrimSpace(p[2:]), 64); err == nil {
						q = f
					}
				}
			}
		}
		if strings.EqualFold(name, coding) {
			return q
		}
		if name == "*" {
			wildcard = q
		}
	}
	return wildcard
}

// CompressionPolicy is the per-request compression policy, resolved from the
// domain the request is for.
//
// Zero value means "use the middleware defaults": compression on, the
// middleware's minimum size, and the built-in content-type list.
type CompressionPolicy struct {
	// Disabled turns compression off for this request entirely.
	Disabled bool
	// MinSize overrides the middleware default when > 0.
	MinSize int
	// Types replaces the built-in compressible content-type prefixes when
	// non-empty. Matching is by prefix, same as the built-in list.
	Types []string
	// Algorithms restricts which encodings may be used ("br", "gzip"). Empty
	// means both, brotli preferred.
	Algorithms []string
}

// allows reports whether enc may be used under this policy.
func (p CompressionPolicy) allows(enc encodingType) bool {
	if len(p.Algorithms) == 0 {
		return true
	}
	want := "gzip"
	if enc == encodingBrotli {
		want = "br"
	}
	for _, a := range p.Algorithms {
		if strings.EqualFold(strings.TrimSpace(a), want) {
			return true
		}
	}
	return false
}

// Compress returns middleware that compresses responses with brotli or gzip.
// Brotli is preferred when the client supports it; gzip is used as fallback.
func Compress(minSize int) Middleware {
	return CompressWith(minSize, nil)
}

// CompressWith is Compress with a per-request policy resolver.
//
// The resolver runs before the domain handler, so it looks the domain up by
// Host itself. Passing nil keeps the previous fixed behaviour.
func CompressWith(minSize int, policyFor func(*http.Request) CompressionPolicy) Middleware {
	if minSize <= 0 {
		minSize = 1024
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			policy := CompressionPolicy{}
			if policyFor != nil {
				policy = policyFor(r)
			}
			if policy.Disabled {
				next.ServeHTTP(w, r)
				return
			}
			// Every response of a negotiated resource names what it was chosen
			// by, a 304 (RFC 9110 §15.4.5) and an identity body included:
			// without it a shared cache hands the variant to everyone (F72902).
			if r.Header.Get("Upgrade") == "" {
				w.Header().Add("Vary", "Accept-Encoding")
			}
			// A conditional request goes through the wrapper too: its 304 is
			// passed on as it is, and a changed file is worth compressing for
			// a returning visitor as for a new one (F73664).

			// Range requests produce 206 responses whose Content-Range
			// describes uncompressed bytes; compressing the partial body
			// would corrupt the download. Never wrap them.
			if r.Header.Get("Range") != "" {
				next.ServeHTTP(w, r)
				return
			}

			// Protocol upgrades (WebSocket) must reach the underlying Hijacker
			// directly. compressResponseWriter is not an http.Hijacker, so
			// wrapping an upgrade request would make the hijack fail with
			// "hijack not supported" and break every browser WebSocket (browsers
			// send Accept-Encoding on the upgrade). Never wrap upgrades.
			if r.Header.Get("Upgrade") != "" {
				next.ServeHTTP(w, r)
				return
			}

			enc := selectEncoding(r.Header.Get("Accept-Encoding"))
			// Fall back to the other encoding when the policy rules one out.
			if enc == encodingBrotli && !policy.allows(enc) && encodingAccepted(r.Header.Get("Accept-Encoding"), "gzip") {
				enc = encodingGzip
			}
			if enc == encodingNone || !policy.allows(enc) {
				next.ServeHTTP(w, r)
				return
			}

			etkinMinSize := minSize
			if policy.MinSize > 0 {
				etkinMinSize = policy.MinSize
			}

			cw := &compressResponseWriter{
				ResponseWriter: w,
				minSize:        etkinMinSize,
				encoding:       enc,
				types:          policy.Types,
			}

			next.ServeHTTP(cw, r)
			// Not deferred: run during a panic's unwind, Close committed a 200
			// for a handler that had written nothing, so Recovery saw a started
			// response and dropped the connection instead of answering 500
			// (F68900). A panicking response is Recovery's to answer or abort.
			cw.Close()
		})
	}
}

// Gzip returns middleware that compresses responses with brotli (preferred) or gzip.
// It is kept for backward compatibility; it delegates to Compress internally.
func Gzip(minSize int) Middleware {
	return Compress(minSize)
}

// compressResponseWriter buffers output until enough data is available to decide
// whether compression is worthwhile, then delegates to brotli or gzip.
type compressResponseWriter struct {
	http.ResponseWriter
	writer      io.WriteCloser // brotli or gzip writer (nil until compression starts)
	encoding    encodingType
	minSize     int
	types       []string // nil = built-in compressible list
	buf         []byte
	wroteHeader bool
	statusCode  int
	compressed  bool
}

func (w *compressResponseWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	// Informational responses do not commit the final status or body policy.
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.statusCode = code
	w.wroteHeader = true

	// Redirect, No Content, Not Modified: no body expected.
	// Flush status immediately — don't buffer, don't compress.
	if code == http.StatusNoContent || code == http.StatusNotModified ||
		(code >= 300 && code < 400) || code < 200 {
		w.compressed = true // prevent future compression attempts
		w.ResponseWriter.WriteHeader(code)
	}
	// For 200 etc., defer WriteHeader until Write decides on compression
}

func (w *compressResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.statusCode = http.StatusOK
		w.wroteHeader = true
	}

	// Buffer until we have enough to decide
	if w.writer == nil && !w.compressed {
		w.buf = append(w.buf, b...)

		if len(w.buf) < w.minSize {
			return len(b), nil
		}

		// Decide: compress or not
		ct := w.Header().Get("Content-Type")
		if ct == "" {
			ct = http.DetectContentType(w.buf)
		}

		// The helpers flush the whole accumulated buffer, so their write count
		// covers previously-buffered bytes too. From this call's perspective all
		// of b was consumed, so return len(b): returning the buffer length would
		// exceed len(b) and trip io.Copy's errInvalidWrite on chunked/streamed
		// responses (proxy, ServeContent) whose small writes cross minSize here.
		var err error
		switch {
		case w.statusCode == http.StatusPartialContent || w.Header().Get("Content-Range") != "":
			// Partial content: Content-Range describes the uncompressed
			// representation — compressing the body would corrupt it.
			_, err = w.flushUncompressed()
		case w.Header().Get("Content-Encoding") != "":
			// Already compressed by upstream (PHP ob_gzip_handler, etc.)
			_, err = w.flushUncompressed()
		case hasNoTransform(w.Header()):
			// A no-transform response is passed through byte for byte (F18301).
			_, err = w.flushUncompressed()
		case w.compressible(ct):
			_, err = w.startCompression()
		default:
			_, err = w.flushUncompressed()
		}
		if err != nil {
			return 0, err
		}
		return len(b), nil
	}

	if w.writer != nil {
		if _, err := w.writer.Write(b); err != nil {
			return 0, err
		}
		return len(b), nil
	}

	return w.ResponseWriter.Write(b)
}

// Flush pushes any buffered or compressed data to the underlying writer so
// streaming responses (SSE) reach the client without waiting for the buffer to
// fill or the handler to return.
func (w *compressResponseWriter) Flush() {
	// Still below minSize: a Flush signals streaming, so emit what we have
	// uncompressed rather than holding it. This also covers a Flush before
	// any Write: flushing the underlying writer commits the headers, so the
	// encoding must be decided (identity) now — compressing later would send
	// gzip bytes under headers that no longer can carry Content-Encoding.
	if w.writer == nil && !w.compressed {
		if !w.wroteHeader {
			w.statusCode = http.StatusOK
			w.wroteHeader = true
		}
		w.flushUncompressed()
	}
	if w.writer != nil {
		if f, ok := w.writer.(interface{ Flush() error }); ok {
			_ = f.Flush()
		}
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the underlying ResponseWriter so net/http's ResponseController
// (and callers that traverse Unwrap chains) can reach Hijack/Flush/deadline
// controls on a writer that supports them.
func (w *compressResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *compressResponseWriter) startCompression() (int, error) {
	w.compressed = true

	// net/http only sniffs a missing Content-Type when no Content-Encoding is
	// set, so sniff here from the uncompressed bytes; otherwise compressed
	// responses lose the type the identity response would get. An explicitly
	// present (even empty) Content-Type key disables sniffing, as in net/http.
	if _, ok := w.Header()["Content-Type"]; !ok {
		w.Header().Set("Content-Type", http.DetectContentType(w.buf))
	}

	// The compressed bytes are a different representation from the identity
	// ones, and Range requests are never compressed, so a strong validator
	// shared by both would let If-Range splice one onto the other. Weaken it
	// the way other servers do (F18300).
	if et := w.Header().Get("ETag"); et != "" && !strings.HasPrefix(et, "W/") {
		w.Header().Set("ETag", "W/"+et)
	}

	switch w.encoding {
	case encodingBrotli:
		w.Header().Set("Content-Encoding", "br")
		w.Header().Del("Content-Length")
		w.ResponseWriter.WriteHeader(w.statusCode)

		br := brotliPool.Get().(*brotli.Writer)
		br.Reset(w.ResponseWriter)
		w.writer = br
	default:
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Del("Content-Length")
		w.ResponseWriter.WriteHeader(w.statusCode)

		gz := gzipPool.Get().(*gzip.Writer)
		gz.Reset(w.ResponseWriter)
		w.writer = gz
	}

	n, err := w.writer.Write(w.buf)
	w.buf = nil
	return n, err
}

func (w *compressResponseWriter) flushUncompressed() (int, error) {
	w.ResponseWriter.WriteHeader(w.statusCode)
	n, err := w.ResponseWriter.Write(w.buf)
	w.buf = nil
	w.compressed = true // prevent re-evaluation
	return n, err
}

func (w *compressResponseWriter) Close() {
	// Flush remaining buffer
	if len(w.buf) > 0 {
		ct := w.Header().Get("Content-Type")
		if ct == "" {
			ct = http.DetectContentType(w.buf)
		}
		if w.compressible(ct) && len(w.buf) >= w.minSize && w.statusCode == http.StatusOK &&
			!hasNoTransform(w.Header()) {
			w.startCompression()
		} else {
			w.flushUncompressed()
		}
	}

	if w.writer != nil {
		w.writer.Close()
		// Return the writer to the appropriate pool
		switch w.encoding {
		case encodingBrotli:
			brotliPool.Put(w.writer)
		default:
			gzipPool.Put(w.writer)
		}
	}

	// If WriteHeader was called but the real ResponseWriter never got it
	// (no Write happened, e.g. empty redirect), flush the status now.
	if w.wroteHeader && w.writer == nil && len(w.buf) == 0 && !w.compressed {
		w.ResponseWriter.WriteHeader(w.statusCode)
	} else if !w.wroteHeader {
		w.ResponseWriter.WriteHeader(http.StatusOK)
	}
}

// hasNoTransform reports whether the response's Cache-Control carries the
// no-transform directive.
func hasNoTransform(h http.Header) bool {
	for _, v := range h.Values("Cache-Control") {
		for _, d := range strings.Split(v, ",") {
			name, _, _ := strings.Cut(strings.TrimSpace(d), "=")
			if strings.EqualFold(strings.TrimSpace(name), "no-transform") {
				return true
			}
		}
	}
	return false
}

// compressible applies the policy's content-type list when it has one,
// otherwise the built-in list.
func (w *compressResponseWriter) compressible(ct string) bool {
	if len(w.types) == 0 {
		return isCompressible(ct)
	}
	ct = strings.ToLower(ct)
	for _, prefix := range w.types {
		if strings.HasPrefix(ct, strings.ToLower(strings.TrimSpace(prefix))) {
			return true
		}
	}
	return false
}

func isCompressible(ct string) bool {
	ct = strings.ToLower(ct)
	for _, prefix := range compressibleTypes {
		if strings.HasPrefix(ct, prefix) {
			return true
		}
	}
	return false
}
