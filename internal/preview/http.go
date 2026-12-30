package preview

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// BodyLimit is the largest body rewritten in either direction. A bigger one
// is passed through unchanged rather than refused.
const BodyLimit = 8 << 20

type ctxKey struct{}

type requestInfo struct{ https bool }

// InRequest reports whether the request is being served for a preview link.
// Such requests are not cached: the cache key would be the real host's.
func InRequest(ctx context.Context) bool {
	_, ok := ctx.Value(ctxKey{}).(requestInfo)
	return ok
}

// ForcedHTTPS reports whether a preview request stands in for an HTTPS
// request to the real site. The preview arrives over plain HTTP; telling the
// site so would make one that is HTTPS-only (WordPress FORCE_SSL_ADMIN, an
// app checking X-Forwarded-Proto) redirect to https:// forever.
func ForcedHTTPS(ctx context.Context) bool {
	ri, ok := ctx.Value(ctxKey{}).(requestInfo)
	return ok && ri.https
}

// PrepareRequest returns a copy of r addressed to the real site: Host is
// primary, preview URLs in Referer, Origin, the query and a text body are
// mapped back to the real origin (so a form saved through the preview does
// not store the preview name, e.g. WordPress siteurl or post content), and
// Accept-Encoding and Range are dropped so the response can be rewritten.
func PrepareRequest(r *http.Request, rw *Rewriter, primary string, realHTTPS bool) *http.Request {
	r2 := r.Clone(context.WithValue(r.Context(), ctxKey{}, requestInfo{https: realHTTPS}))
	r2.Host = primary
	r2.URL.Host = ""
	r2.Header.Del("Accept-Encoding")
	r2.Header.Del("Range")
	r2.Header.Del("If-Range")
	for _, k := range []string{"Referer", "Origin"} {
		if v := r2.Header.Get(k); v != "" {
			r2.Header.Set(k, rw.ToRealString(v))
		}
	}
	if q := rw.ToRealString(r2.URL.RawQuery); q != r2.URL.RawQuery {
		r2.URL.RawQuery = q
		path, _, _ := strings.Cut(r2.RequestURI, "?")
		r2.RequestURI = path + "?" + q
	}
	if r.Body != nil && r.Body != http.NoBody && r.Header.Get("Content-Encoding") == "" && textRequest(r.Header.Get("Content-Type")) {
		head, err := io.ReadAll(io.LimitReader(r.Body, BodyLimit+1))
		switch {
		case err != nil || len(head) > BodyLimit:
			// Too big (or unreadable): forward what was read plus the rest,
			// unchanged.
			tail := io.Reader(r.Body)
			if err != nil {
				tail = io.MultiReader(&readErrorOnce{err: err}, tail)
			}
			r2.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(head), tail), r.Body}
		default:
			body := rw.ToReal(head)
			r2.Body = io.NopCloser(bytes.NewReader(body))
			r2.ContentLength = int64(len(body))
			r2.Header.Set("Content-Length", strconv.Itoa(len(body)))
			r2.TransferEncoding = nil
		}
	}
	return r2
}

// readErrorOnce replays an error already consumed while inspecting a body.
// A later read can still continue with the original reader.
type readErrorOnce struct{ err error }

func (r *readErrorOnce) Read([]byte) (int, error) {
	if r.err == nil {
		return 0, io.EOF
	}
	err := r.err
	r.err = nil
	return 0, err
}

func textRequest(ct string) bool {
	mt, _, _ := mime.ParseMediaType(ct)
	switch {
	case mt == "application/x-www-form-urlencoded", strings.HasPrefix(mt, "text/"),
		mt == "application/json", strings.HasSuffix(mt, "+json"),
		mt == "application/xml", strings.HasSuffix(mt, "+xml"):
		return true
	}
	return false
}

func textResponse(ct string) bool {
	mt, _, _ := mime.ParseMediaType(ct)
	switch {
	case mt == "text/event-stream":
		return false
	case strings.HasPrefix(mt, "text/"),
		mt == "application/javascript", mt == "application/x-javascript", mt == "application/ecmascript",
		mt == "application/json", strings.HasSuffix(mt, "+json"),
		mt == "application/xml", strings.HasSuffix(mt, "+xml"):
		return true
	}
	return false
}

// ResponseWriter rewrites a response for the preview host. Text bodies up to
// BodyLimit are buffered and rewritten; everything else (binary, encoded,
// partial, oversized, streamed) passes through with only its headers fixed.
// Call Finish after the handler returns.
type ResponseWriter struct {
	w         http.ResponseWriter
	rw        *Rewriter
	head      bool
	started   bool // WriteHeader seen (final status)
	buffering bool
	status    int
	buf       bytes.Buffer
}

// NewResponseWriter wraps w for a request with the given method.
func NewResponseWriter(w http.ResponseWriter, rw *Rewriter, method string) *ResponseWriter {
	return &ResponseWriter{w: w, rw: rw, head: method == http.MethodHead}
}

func (p *ResponseWriter) Header() http.Header { return p.w.Header() }

func (p *ResponseWriter) WriteHeader(code int) {
	if p.started {
		return
	}
	p.fixHeaders()
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		p.w.WriteHeader(code) // informational (103 Early Hints): headers only
		return
	}
	p.started = true
	p.status = code
	h := p.w.Header()
	passthrough := code == http.StatusSwitchingProtocols || code == http.StatusPartialContent ||
		code == http.StatusNoContent || code == http.StatusNotModified ||
		h.Get("Content-Encoding") != "" || (h.Get("Content-Type") != "" && !textResponse(h.Get("Content-Type")))
	if p.head && !passthrough {
		// Only a transformed GET representation has an unknown HEAD length.
		h.Del("Content-Length")
	}
	if p.head || passthrough {
		p.w.WriteHeader(code)
		return
	}
	p.buffering = true
	h.Del("Content-Length")
}

func (p *ResponseWriter) Write(b []byte) (int, error) {
	if !p.started {
		p.WriteHeader(http.StatusOK)
	}
	if !p.buffering {
		return p.w.Write(b)
	}
	if p.buf.Len()+len(b) > BodyLimit {
		p.buffering = false
		p.w.WriteHeader(p.status)
		if _, err := p.w.Write(p.buf.Bytes()); err != nil {
			return 0, err
		}
		p.buf.Reset()
		return p.w.Write(b)
	}
	return p.buf.Write(b)
}

// Finish writes a buffered response.
func (p *ResponseWriter) Finish() {
	if !p.started {
		p.fixHeaders()
		return
	}
	if !p.buffering {
		return
	}
	p.buffering = false
	body := p.buf.Bytes()
	h := p.w.Header()
	ct := h.Get("Content-Type")
	if ct == "" && len(body) > 0 {
		ct = http.DetectContentType(body)
		h.Set("Content-Type", ct)
	}
	if textResponse(ct) {
		body = p.rw.ToPreview(body)
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	p.w.WriteHeader(p.status)
	_, _ = p.w.Write(body)
}

func (p *ResponseWriter) fixHeaders() {
	h := p.w.Header()
	for _, k := range []string{"Location", "Content-Location", "Refresh", "Link", "Access-Control-Allow-Origin"} {
		if vs := h.Values(k); len(vs) > 0 {
			h.Del(k)
			for _, v := range vs {
				h.Add(k, p.rw.ToPreviewString(v))
			}
		}
	}
	if vs := h.Values("Set-Cookie"); len(vs) > 0 {
		h.Del("Set-Cookie")
		for _, v := range vs {
			h.Add("Set-Cookie", fixSetCookie(v))
		}
	}
	// Every policy: a response can carry several (UWAS's security_headers
	// one plus the application's), and each is enforced (F72601).
	for _, k := range []string{"Content-Security-Policy", "Content-Security-Policy-Report-Only"} {
		if vs := h.Values(k); len(vs) > 0 {
			h.Del(k)
			for _, v := range vs {
				h.Add(k, fixCSP(v, p.rw))
			}
		}
	}
	h.Del("Strict-Transport-Security")
	h.Del("Alt-Svc") // no certificate for the preview name
	h.Set("X-Robots-Tag", "noindex, nofollow")
	// The token is in the hostname: keep it out of the Referer sent to the
	// third-party assets and links a site has.
	h.Set("Referrer-Policy", "same-origin")
}

// Flush passes through unless the body is being buffered for rewriting.
func (p *ResponseWriter) Flush() {
	if !p.started {
		p.WriteHeader(http.StatusOK)
	}
	if p.buffering {
		return
	}
	if f, ok := p.w.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack lets WebSocket upgrades through.
func (p *ResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := p.w.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (p *ResponseWriter) Unwrap() http.ResponseWriter { return p.w }
