package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
	"golang.org/x/net/http/httpguts"
)

// Handler handles reverse proxy requests with load balancing.
type Handler struct {
	logger *logger.Logger
	// wsOffHinted: host -> time of the last "WebSocket is off" hint.
	wsOffHinted sync.Map
	transports  sync.Map // proxyTransportKey -> http.RoundTripper
}

type proxyTransportKey struct {
	host               string
	connectTimeout     time.Duration
	readTimeout        time.Duration
	writeTimeout       time.Duration
	allowPrivate       bool
	insecureSkipVerify bool
	grpc               bool
}

const maxBufferedResponseBytes int64 = 16 << 20 // 16MB cap for buffer_response mode

// MaxResponseHeaderBytes bounds the header block of an upstream response. The
// transports left it to net/http's default of 10 MiB, so one upstream could
// make every response carry, and the proxy parse and forward, megabytes of
// headers, where the request side stops at 1 MiB (F14703).
const MaxResponseHeaderBytes int64 = 1 << 20

func New(log *logger.Logger) *Handler {
	return &Handler{logger: log}
}

// getTransport returns a per-domain transport with configured timeouts.
func (h *Handler) getTransport(domain *config.Domain) http.RoundTripper {
	connectTimeout := 5 * time.Second
	if domain.Proxy.Timeouts.Connect.Duration > 0 {
		connectTimeout = domain.Proxy.Timeouts.Connect.Duration
	}

	// ResponseHeaderTimeout: default 30s, prevents slowloris on upstream connections
	headerTimeout := 30 * time.Second
	if domain.Proxy.Timeouts.Read.Duration > 0 {
		headerTimeout = domain.Proxy.Timeouts.Read.Duration
	}

	writeTimeout := 60 * time.Second
	if domain.Proxy.Timeouts.Write.Duration > 0 {
		writeTimeout = domain.Proxy.Timeouts.Write.Duration
	}
	key := proxyTransportKey{
		host:               domain.Host,
		connectTimeout:     connectTimeout,
		readTimeout:        headerTimeout,
		writeTimeout:       writeTimeout,
		allowPrivate:       domain.Proxy.AllowPrivateUpstreams,
		insecureSkipVerify: domain.Proxy.InsecureSkipVerify,
		grpc:               domain.Proxy.GRPC,
	}
	if t, ok := h.transports.Load(key); ok {
		return t.(http.RoundTripper)
	}

	dialer := &net.Dialer{
		Timeout:   connectTimeout,
		KeepAlive: 30 * time.Second,
		Control:   config.ProxyDialControl(domain.Proxy.AllowPrivateUpstreams),
	}
	t := &http.Transport{
		DialContext:            dialer.DialContext,
		ResponseHeaderTimeout:  headerTimeout,
		MaxResponseHeaderBytes: MaxResponseHeaderBytes,
		WriteBufferSize:        64 * 1024,
		MaxIdleConns:           100,
		MaxIdleConnsPerHost:    10,
		IdleConnTimeout:        90 * time.Second,
		ExpectContinueTimeout:  writeTimeout,
		// Go disables HTTP/2 when a custom DialContext is set; opt back in
		// explicitly so modern HTTPS origins (Cloudflare, h2-preferred CDNs)
		// negotiate h2 via ALPN. Falls back to HTTP/1.1 transparently when
		// the upstream doesn't advertise h2 — safe to leave on for every
		// HTTPS upstream. gRPC/h2c still relies on the same flag.
		ForceAttemptHTTP2: true,
	}

	// TLS config — only override the default when the operator opts into
	// skipping cert verification (self-signed origin, private CA, hostname
	// mismatch). Leaving TLSClientConfig nil otherwise keeps Go's secure
	// defaults (system roots, verify peer, SNI from URL.Host).
	if domain.Proxy.InsecureSkipVerify {
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // #nosec G402 — opt-in via per-domain config
		// Surface this MITM-exposing opt-in so it can't be enabled silently.
		// Cached per domain, so this logs once per domain, not per request.
		if h.logger != nil {
			h.logger.Warn("proxy upstream TLS verification DISABLED — MITM possible on the UWAS→backend hop",
				"domain", domain.Host)
		}
	}

	var rt http.RoundTripper = t

	// proxy.grpc was dead configuration: nothing read the field. The comment
	// above claims "gRPC/h2c still relies on the same flag", but
	// ForceAttemptHTTP2 only negotiates h2 over TLS via ALPN. A cleartext
	// http:// upstream still gets HTTP/1.1, and gRPC does not run on
	// HTTP/1.1 — so a domain configured for gRPC could not proxy it.
	//
	// h2c has no negotiation: the client must decide to speak HTTP/2 on a
	// plaintext connection. That is what the flag now selects, for cleartext
	// upstreams only; https:// keeps the standard transport, which already
	// reaches h2 through ALPN.
	if domain.Proxy.GRPC {
		// A clone keeps the dialer (with its SSRF Control) and the timeouts.
		// net/http uses unencrypted HTTP/2 for http:// URLs when the protocol
		// set includes UnencryptedHTTP2 and excludes HTTP1, so this transport
		// is h2c-only and is used only for cleartext upstreams.
		h2c := t.Clone()
		var protos http.Protocols
		protos.SetUnencryptedHTTP2(true)
		h2c.Protocols = &protos
		rt = &grpcRoundTripper{std: t, h2c: h2c}
	}

	actual, _ := h.transports.LoadOrStore(key, rt)
	return actual.(http.RoundTripper)
}

// grpcRoundTripper sends cleartext requests over h2c and everything else over
// the standard transport, so a domain with both http:// and https:// upstreams
// keeps working when proxy.grpc is on.
type grpcRoundTripper struct {
	std *http.Transport
	h2c *http.Transport
}

func (g *grpcRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL != nil && r.URL.Scheme == "http" {
		return g.h2c.RoundTrip(r)
	}
	return g.std.RoundTrip(r)
}

func (g *grpcRoundTripper) CloseIdleConnections() {
	g.std.CloseIdleConnections()
	g.h2c.CloseIdleConnections()
}

// ResetTransports closes idle upstream connections and removes cached
// transports after a config reload. Active requests retain their transport;
// subsequent requests rebuild one from the current domain policy.
func (h *Handler) ResetTransports() {
	h.transports.Range(func(key, value any) bool {
		if c, ok := value.(interface{ CloseIdleConnections() }); ok {
			c.CloseIdleConnections()
		}
		h.transports.Delete(key)
		return true
	})
}

// Serve proxies the request to an upstream backend.
func (h *Handler) Serve(ctx *router.RequestContext, domain *config.Domain, pool *UpstreamPool, balancer Balancer) {
	backends := pool.Healthy()
	if len(backends) == 0 {
		ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway — no healthy upstreams")
		return
	}

	// WebSocket: tunnel raw TCP instead of HTTP round-trip
	if domain.Proxy.WebSocket && IsWebSocketUpgrade(ctx.Request) {
		h.serveWebSocketPool(ctx, domain, backends, balancer)
		return
	}

	if !domain.Proxy.WebSocket && IsWebSocketUpgrade(ctx.Request) {
		h.hintWebSocketOff(domain.Host)
	}

	maxRetries := domain.Proxy.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 2
	}
	// Every attempt needs an untried backend; one more pass than that only
	// reached the generic "all backends failed" and dropped the classified
	// cause of the last failure (F19800).
	if maxRetries > len(backends)-1 {
		maxRetries = len(backends) - 1
	}

	// Buffer the request body so we can retry
	var bodyBytes []byte
	if ctx.Request.Body != nil {
		// Unknown/large bodies are streamed to avoid unbounded memory usage, and
		// retried only while nothing of them has been read (see streamedBody).
		if ctx.Request.ContentLength >= 0 && ctx.Request.ContentLength <= maxRetryBodyBytes {
			limited := io.LimitReader(ctx.Request.Body, maxRetryBodyBytes+1)
			var err error
			bodyBytes, err = io.ReadAll(limited)
			ctx.Request.Body.Close()
			if err != nil {
				clientBodyError(ctx, err)
				return
			}
			if int64(len(bodyBytes)) > maxRetryBodyBytes {
				ctx.Response.Error(http.StatusRequestEntityTooLarge, "413 Request Entity Too Large")
				return
			}
		}
	}

	for attempt := 0; attempt <= maxRetries; attempt++ {
		backend := balancer.Select(backends, ctx.Request)
		if backend == nil {
			ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway — no backend selected")
			return
		}

		if attempt > 0 {
			h.logger.Warn("retrying upstream request",
				"attempt", attempt,
				"backend", backend.URL.String(),
				"path", ctx.Request.URL.Path,
				"request_id", ctx.Request.Header.Get("X-Request-ID"),
			)
		}

		backend.ActiveConns.Add(1)
		backend.TotalReqs.Add(1)

		ctx.Upstream = backend.URL.String()

		// Build upstream request. RawPath must be copied alongside Path so the
		// original percent-encoding (e.g. %2F, %2e%2e%2f) is preserved when the
		// URL is re-serialized — otherwise the backend sees a decoded/normalized
		// path the front-end guards never inspected.
		upstreamURL := *backend.URL
		upstreamURL.Path = ctx.Request.URL.Path
		upstreamURL.RawPath = ctx.Request.URL.RawPath
		upstreamURL.RawQuery = ctx.Request.URL.RawQuery
		upstreamURL.ForceQuery = ctx.Request.URL.ForceQuery

		// SSRF protection: local app upstreams are allowed, but metadata and
		// link-local ranges remain blocked even when private upstreams are enabled.
		if err := proxyUpstreamSafetyCheck(domain, upstreamURL.String()); err != nil {
			backend.ActiveConns.Add(-1)
			backend.TotalFails.Add(1)
			// Log the backend, not upstreamURL: that carries the visitor's query
			// string (tokens, signed URLs), which the access log redacts (F2111).
			h.logger.Warn("proxy SSRF blocked", "upstream", backend.URL.Redacted(), "error", err)
			ctx.Response.Error(http.StatusForbidden, "403 Forbidden — upstream blocked (SSRF protection)")
			return
		}

		// Per-backend timeout via request context
		readTimeout := 60 * time.Second
		if domain.Proxy.Timeouts.Read.Duration > 0 {
			readTimeout = domain.Proxy.Timeouts.Read.Duration
		}

		// The read timeout bounds the wait for response headers and then the
		// gap between body reads, not the whole exchange: a deadline over the
		// full transfer cut off event streams and large downloads that were
		// still delivering data (F3701).
		reqCtx, cancelCtx := context.WithCancel(ctx.Request.Context())
		var timedOut atomic.Bool
		readTimer := time.AfterFunc(readTimeout, func() {
			timedOut.Store(true)
			cancelCtx()
		})
		cancel := func() {
			readTimer.Stop()
			cancelCtx()
		}

		var body io.Reader
		var upload *streamedBody
		if bodyBytes != nil {
			body = bytes.NewReader(bodyBytes)
		} else if ctx.Request.Body != nil {
			// A streamed upload is silence-bounded like the response: the timer
			// restarts on every client read, so a slow but steady upload is not
			// cut off at the read timeout (F4000).
			upload = &streamedBody{rc: ctx.Request.Body, reset: func() { readTimer.Reset(readTimeout) }}
			body = upload
		}

		proxyReq, err := http.NewRequestWithContext(
			reqCtx,
			ctx.Request.Method,
			upstreamURL.String(),
			body,
		)
		if err != nil {
			cancel()
			backend.ActiveConns.Add(-1)
			backend.TotalFails.Add(1)
			ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway")
			return
		}

		if domain.Proxy.PreserveHost {
			proxyReq.Host = ctx.Request.Host
		}

		// The streamed body's concrete type hides its length from
		// NewRequestWithContext, which would send it chunked; keep the client's
		// Content-Length for upstreams that require one (F4001).
		if upload != nil && ctx.Request.ContentLength > 0 {
			proxyReq.ContentLength = ctx.Request.ContentLength
		}

		// Copy headers
		for key, vals := range ctx.Request.Header {
			for _, v := range vals {
				proxyReq.Header.Add(key, v)
			}
		}

		// A fully buffered body needs no 100-continue handshake: the client has
		// already been answered and every byte is in hand. Forwarding Expect
		// made the transport hold the body for the write timeout (60s by
		// default) when the upstream never sends 100 Continue (F40301). A
		// streamed body keeps it so the upstream can refuse a large upload.
		if bodyBytes != nil {
			proxyReq.Header.Del("Expect")
		}

		// Remove hop-by-hop headers BEFORE adding the proxy headers: the
		// client's Connection header may name X-Forwarded-For / X-Real-IP,
		// and laundering after the Set calls would delete the authoritative
		// values UWAS just wrote (the location proxy in internal/server
		// already uses this order).
		teTrailers := acceptsTrailers(proxyReq.Header)
		removeHopByHop(proxyReq.Header)
		KeepUserAgentAbsent(proxyReq.Header)
		if teTrailers {
			proxyReq.Header.Set("Te", "trailers")
		}
		stripClientForwarded(proxyReq.Header)

		// Add proxy headers
		fwdIP := resolvedClientIP(ctx)
		proxyReq.Header.Set("X-Forwarded-For", fwdIP)
		proxyReq.Header.Set("X-Forwarded-Proto", forwardedProto(ctx))
		proxyReq.Header.Set("X-Forwarded-Host", ctx.Request.Host)
		proxyReq.Header.Set("X-Real-IP", fwdIP)

		// W3C Trace Context: propagate or generate traceparent
		if proxyReq.Header.Get("Traceparent") == "" {
			proxyReq.Header.Set("Traceparent", generateTraceparent())
		}

		// Execute
		resp, err := h.getTransport(domain).RoundTrip(proxyReq)
		if err != nil {
			cancel()
			backend.ActiveConns.Add(-1)
			// The client's own broken or oversized upload says nothing about
			// the backend (F72959).
			if bodyErr := upload.clientErr(); bodyErr != nil && !timedOut.Load() {
				clientBodyError(ctx, bodyErr)
				return
			}
			backend.TotalFails.Add(1)
			h.logger.Error("upstream error",
				"backend", backend.URL.String(),
				"request_id", ctx.Request.Header.Get("X-Request-ID"),
				"error", err,
				"error_class", classifyUpstreamErr(err),
			)

			// Don't retry if the original client request context is done.
			// A deadline — observed on the client context OR surfaced directly
			// by the transport (this attempt's read-timeout) — is a gateway
			// timeout, not a bad gateway.
			// A connect that timed out is the exception: the request was never
			// sent, so the next backend may take it (F72880).
			if ctx.Request.Context().Err() == context.DeadlineExceeded || timedOut.Load() ||
				(isTimeoutErr(err) && !isDialErr(err)) {
				ctx.Response.Error(http.StatusGatewayTimeout, "504 Gateway Timeout")
				return
			}
			if ctx.Request.Context().Err() != nil {
				ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway — "+classifyUpstreamErr(err))
				return
			}

			// If there are more retries available, continue to next backend
			if attempt < maxRetries && isRetryableError(err) && canReplayRequest(ctx.Request, err) &&
				(upload == nil || (isDialErr(err) && !upload.touched.Load())) {
				// Healthy returns a request-local slice. Let the configured
				// balancer choose again from only the untried backends.
				backends = slices.DeleteFunc(backends, func(b *Backend) bool { return b == backend })
				continue
			}

			// Final failure: a timed-out upstream is a 504, everything else 502.
			if isTimeoutErr(err) || timedOut.Load() {
				ctx.Response.Error(http.StatusGatewayTimeout, "504 Gateway Timeout")
				return
			}
			ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway — "+classifyUpstreamErr(err))
			return
		}

		upstreamBody := &idleResetBody{ReadCloser: resp.Body, reset: func() { readTimer.Reset(readTimeout) }, pause: func() { readTimer.Stop() }}
		resp.Body = upstreamBody

		// NOTE: cancel() must be called AFTER resp.Body is fully read.
		// Calling it before io.Copy truncates large responses because the
		// canceled context closes the underlying connection mid-stream.

		copyResponseHeaders(ctx, resp.Header, backend)

		// Set sticky session cookie if the balancer is sticky
		if sb, ok := balancer.(*StickyBalancer); ok {
			SetStickyCookie(ctx.Response, sb.CookieName, backend.URL.Host, sb.TTL, ctx.Request.TLS != nil)
		}

		// Write status + body
		ctx.Response.WriteHeader(resp.StatusCode)
		useBufferedResponse := domain.Proxy.BufferResponse &&
			resp.ContentLength >= 0 &&
			resp.ContentLength <= maxBufferedResponseBytes
		if useBufferedResponse {
			// Buffered mode: read entire upstream response, then write to client.
			// Frees upstream connection faster for slow clients.
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			backend.ActiveConns.Add(-1)
			cancel()
			if readErr != nil {
				h.logger.Error("error reading upstream response body", "backend", backend.URL.String(), "error", readErr)
				// Do not write partial body — upstream connection was broken.
				// Headers already sent; cannot change status code.
				markIncomplete(ctx)
				abortTruncated(ctx)
				return
			}
			if len(body) > 0 {
				ctx.Response.Write(body)
			}
			ForwardTrailers(ctx.Response.Header(), resp.Trailer)
		} else {
			// Streaming mode (default): pipe upstream → client directly.
			// Unknown-length and event-stream bodies are flushed per write,
			// as httputil.ReverseProxy does, so SSE/long-poll data is not
			// held in the server's write buffer while the upstream is open.
			var dst io.Writer = ctx.Response
			if resp.ContentLength == -1 || isEventStream(resp.Header) {
				dst = flushWriter{ctx.Response}
			}
			if _, err := io.Copy(dst, resp.Body); err != nil {
				h.logger.Error("error copying upstream response body",
					"backend", backend.URL.String(),
					"error", err,
				)
				markIncomplete(ctx)
			}
			// Trailers (e.g. gRPC's grpc-status) are only populated once
			// the body has been read to EOF.
			ForwardTrailers(ctx.Response.Header(), resp.Trailer)
			resp.Body.Close()
			backend.ActiveConns.Add(-1)
			cancel() // safe now — body fully consumed
			if upstreamBody.err != nil {
				abortTruncated(ctx)
			}
		}
		return
	}

	// All retries exhausted
	ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway — all backends failed")
}

// copyResponseHeaders puts the upstream's headers on the response. Assignment
// replaces UWAS defaults when the upstream owns a header (notably security
// headers), while preserving multi-value headers such as Set-Cookie.
func copyResponseHeaders(ctx *router.RequestContext, upstream http.Header, backend *Backend) {
	h := ctx.Response.Header()
	for key, vals := range upstream {
		if key == "Vary" {
			mergeVary(h, vals)
			continue
		}
		if key == "Set-Cookie" {
			// UWAS may already have queued a cookie of its own (the canary
			// stickiness cookie); the upstream's cookies add to it instead
			// of replacing the list (F40300).
			h[key] = append(h[key], vals...)
			continue
		}
		h[key] = append([]string(nil), vals...)
	}
	removeHopByHop(h)
	RewriteBackendLocation(h, backend.URL, forwardedProto(ctx), ctx.Request.Host)
}

// markIncomplete keeps a response that broke off midway, on either side, out of
// the page cache, which would serve the partial body to every later visitor.
// The status line and headers are already sent; only the server reads this.
func markIncomplete(ctx *router.RequestContext) {
	ctx.Response.Header().Set("Cache-Control", "no-store")
}

// abortTruncated aborts the response to a client after the upstream broke off
// mid-body. Returning normally would end the partial body as a complete one and
// the client could not tell (F72879).
//
// Left alone are a request whose client is gone (nobody to tell), one not
// served by an HTTP server (background revalidation, tests), and an ESI
// fragment, whose panic would take down the page that includes it. The address
// key is the one that both net/http and the HTTP/3 server set.
func abortTruncated(ctx *router.RequestContext) {
	r := ctx.Request
	if r.Context().Err() != nil || r.Context().Value(http.LocalAddrContextKey) == nil || r.Header.Get("X-ESI-Subrequest") != "" {
		return
	}
	panic(http.ErrAbortHandler)
}

func proxyUpstreamSafetyCheck(domain *config.Domain, rawURL string) error {
	if domain.Proxy.AllowPrivateUpstreams {
		return config.IsPrivateProxyUpstreamSafe(rawURL)
	}
	return config.IsProxyUpstreamSafe(rawURL)
}

// isRetryableError checks if the error is a connection-level error worth retrying.
// isTimeoutErr reports whether an upstream error is a deadline/timeout —
// either a context deadline (the per-attempt read-timeout or the client
// request deadline) or a network-level timeout. Such errors map to 504
// Gateway Timeout rather than 502 Bad Gateway.
func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return false
}

// isDialErr reports a failure to connect: the request never left UWAS.
func isDialErr(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// canReplayRequest reports whether a failed attempt may be sent to another
// backend. A dial failure means the request never left UWAS; otherwise the
// upstream may already have acted on it, so only idempotent methods (RFC 9110
// §9.2.2) or requests carrying an idempotency key are replayed.
func canReplayRequest(r *http.Request, err error) bool {
	if isDialErr(err) {
		return true
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace,
		http.MethodPut, http.MethodDelete:
		return true
	}
	return r.Header.Get("Idempotency-Key") != "" || r.Header.Get("X-Idempotency-Key") != ""
}

// mergeVary adds the upstream's Vary fields to the ones UWAS already set
// (Accept-Encoding from compression, Origin from CORS). Vary lists every
// request header the response depended on, so replacing it would tell a shared
// cache that a gzip or CORS-specific response varies only by the upstream's
// headers (F4002).
func mergeVary(h http.Header, upstream []string) {
	have := make(map[string]bool)
	for _, v := range h.Values("Vary") {
		for _, name := range strings.Split(v, ",") {
			have[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	for _, v := range upstream {
		for _, name := range strings.Split(v, ",") {
			name = strings.TrimSpace(name)
			if name == "" || have[strings.ToLower(name)] {
				continue
			}
			have[strings.ToLower(name)] = true
			h.Add("Vary", name)
		}
	}
}

// ForwardTrailers sends on the upstream's trailers (gRPC's grpc-status), which
// are known once the body has been read, using net/http's TrailerPrefix so they
// work after WriteHeader. Hop-by-hop fields and names a trailer must not carry
// (RFC 9110 section 6.5.1) are left out: a client merging them would change
// framing, caching or authentication after the fact (F72983, F73022).
func ForwardTrailers(dst, trailer http.Header) {
	if len(trailer) == 0 {
		return
	}
	trailer = trailer.Clone()
	removeHopByHop(trailer)
	for k, vv := range trailer {
		if !httpguts.ValidTrailerHeader(k) || k == "Set-Cookie" {
			continue
		}
		for _, v := range vv {
			dst.Add(http.TrailerPrefix+k, v)
		}
	}
}

// idleResetBody runs the read timeout only while a read waits for the upstream,
// so it measures the upstream's silence: not total transfer time, nor the time a
// write waits for a client that paused (F73199; global.timeouts.write bounds
// that one).
type idleResetBody struct {
	io.ReadCloser
	reset, pause func()
	err          error // the error that ended the body early, nil after a clean EOF
}

func (b *idleResetBody) Read(p []byte) (int, error) {
	b.reset()
	n, err := b.ReadCloser.Read(p)
	b.pause()
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}

// streamedBody hands a request body too large (or of unknown length) to buffer
// to the transport.
//
// Until its first Read the body is intact, so Close leaves the client's body
// open: a backend that refused the connection closes it unread, and the next
// one can still send it (F72961). The HTTP server closes it in the end.
type streamedBody struct {
	rc      io.ReadCloser
	reset   func() // restarts the read timeout on client data
	touched atomic.Bool
	closed  atomic.Bool
	readErr atomic.Pointer[error]
}

func (b *streamedBody) Read(p []byte) (int, error) {
	b.touched.Store(true)
	n, err := b.rc.Read(p)
	if n > 0 {
		b.reset()
	}
	// After Close a read fails because the transport gave up, not the client.
	if err != nil && err != io.EOF && !b.closed.Load() {
		b.readErr.CompareAndSwap(nil, &err)
	}
	return n, err
}

func (b *streamedBody) Close() error {
	b.closed.Store(true)
	if !b.touched.Load() {
		return nil
	}
	return b.rc.Close()
}

// clientErr is the error that ended the client's upload early, or nil.
func (b *streamedBody) clientErr() error {
	if b == nil {
		return nil
	}
	if err := b.readErr.Load(); err != nil {
		return *err
	}
	return nil
}

// clientBodyError answers a request whose body could not be read from the
// client: 413 past a size limit, 400 for a malformed or cut-off body. Neither
// is a gateway failure, which callers count against the upstream (F72959).
func clientBodyError(ctx *router.RequestContext, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		ctx.Response.Error(http.StatusRequestEntityTooLarge, "413 Request Entity Too Large")
		return
	}
	ctx.Response.Error(http.StatusBadRequest, "400 Bad Request")
}

func isEventStream(h http.Header) bool {
	ct := h.Get("Content-Type")
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return strings.EqualFold(strings.TrimSpace(ct), "text/event-stream")
}

// flushWriter flushes after every successful write.
type flushWriter struct{ w *router.ResponseWriter }

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err == nil {
		f.w.Flush()
	}
	return n, err
}

func isRetryableError(err error) bool {
	if err == nil {
		return false
	}
	// Connection refused, timeout, etc. are retryable
	if _, ok := err.(net.Error); ok {
		return true
	}
	errStr := err.Error()
	return strings.Contains(errStr, "connection refused") ||
		strings.Contains(errStr, "no such host") ||
		strings.Contains(errStr, "connection reset")
}

// "Trailer" (not "Trailers": RFC 2616 errata 4522) and the legacy
// "Proxy-Connection" are laundered too, as net/http/httputil.ReverseProxy does
// (F2321).
var hopByHopHeaders = []string{
	"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer",
	"Transfer-Encoding", "Upgrade",
}

// acceptsTrailers reports whether the client's TE field lists "trailers", the
// one value passed on to the backend even though TE is hop-by-hop (F25500).
func acceptsTrailers(h http.Header) bool {
	for _, v := range h.Values("Te") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "trailers") {
				return true
			}
		}
	}
	return false
}

// RemoveHopByHop strips hop-by-hop headers (RFC 9110 §7.6.1) from h,
// including fields NAMED by Connection. Exported for the location proxy in
// internal/server, which must apply the same laundering as the domain proxy.
func RemoveHopByHop(h http.Header) { removeHopByHop(h) }

// KeepUserAgentAbsent stops net/http from adding its own "Go-http-client/1.1"
// to a request whose client sent no User-Agent: an empty value is not written
// on the wire, a missing one is filled in (F73232).
func KeepUserAgentAbsent(h http.Header) {
	if _, ok := h["User-Agent"]; !ok {
		h.Set("User-Agent", "")
	}
}

// AcceptsTrailers reports whether h's TE field lists "trailers"; callers that
// launder hop-by-hop headers re-add `TE: trailers` afterwards (F25500, F25800).
func AcceptsTrailers(h http.Header) bool { return acceptsTrailers(h) }

func removeHopByHop(h http.Header) {
	// RFC 7230 §6.1: "Connection" may name *additional* headers that are
	// hop-by-hop for this connection ("Connection: X-Secret"). Those must be
	// dropped too, or a client chooses which header gets laundered to the
	// upstream. Read the names before deleting Connection itself. Header field
	// names are case-insensitive and http.Header.Del canonicalizes the key, so
	// a lowercase name in Connection still removes the canonical header.
	for _, value := range h.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, key := range hopByHopHeaders {
		h.Del(key)
	}
}

// classifyUpstreamErr maps a transport-layer error to a short, stable label
// suitable for the 502 response body. The goal is to give an operator
// reading `curl -v` enough hint to know whether to look at DNS, TLS,
// timeouts, or the origin itself — without leaking the full Go error
// string (which can include internal addresses or stack-ish noise).
// The matching is intentionally pattern-based: Go's net/http does not
// expose typed errors for most transport failures, so we sniff the
// canonical error substrings.
func classifyUpstreamErr(err error) string {
	if err == nil {
		return "no upstream error"
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "x509:") || strings.Contains(s, "certificate"):
		return "TLS certificate verification failed (consider proxy.insecure_skip_verify)"
	case strings.Contains(s, "tls:"):
		return "TLS handshake failed"
	case strings.Contains(s, "no such host"):
		return "DNS lookup failed for upstream"
	case strings.Contains(s, "connection refused"):
		return "upstream refused connection"
	case strings.Contains(s, "connection reset"):
		return "upstream reset the connection"
	case strings.Contains(s, "i/o timeout") || strings.Contains(s, "deadline exceeded"):
		return "upstream timed out"
	case strings.Contains(s, "network is unreachable") || strings.Contains(s, "no route to host"):
		return "upstream unreachable from this network"
	case strings.Contains(s, "http2:"):
		return "HTTP/2 protocol error from upstream"
	case strings.Contains(s, "EOF"):
		return "upstream closed the connection prematurely"
	}
	return "upstream connection failed"
}

// clientForwardedHeaders are forwarding headers UWAS never writes itself.
// Backends such as Spring's ForwardedHeaderFilter prefer them over the
// X-Forwarded-For/Proto/Host values UWAS sets, so a client-supplied copy would
// let the client choose the address, scheme, host or path prefix the app sees.
var clientForwardedHeaders = []string{
	"Forwarded", "X-Forwarded-Port", "X-Forwarded-Prefix",
	"X-Forwarded-Server", "X-Forwarded-Ssl", "X-Forwarded-Scheme",
}

func isClientForwardedHeader(key string) bool {
	for _, n := range clientForwardedHeaders {
		if strings.EqualFold(key, n) {
			return true
		}
	}
	return false
}

func stripClientForwarded(h http.Header) {
	for _, n := range clientForwardedHeaders {
		h.Del(n)
	}
}

func resolvedClientIP(ctx *router.RequestContext) string {
	if ctx != nil && ctx.RemoteIP != "" {
		return ctx.RemoteIP
	}
	return clientIP(ctx.Request)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func forwardedProto(ctx *router.RequestContext) string {
	if ctx.IsHTTPS {
		return "https"
	}
	return "http"
}

// generateTraceparent creates a W3C Trace Context traceparent header.
// Format: 00-<trace-id>-<span-id>-01
// See https://www.w3.org/TR/trace-context/
func generateTraceparent() string {
	var traceID [16]byte
	var spanID [8]byte
	if _, err := rand.Read(traceID[:]); err != nil {
		// Fallback: use timestamp-based prefix so trace ID is at least unique per-second
		ms := uint64(time.Now().UnixMilli())
		traceID[0] = byte(ms >> 40)
		traceID[1] = byte(ms >> 32)
		traceID[2] = byte(ms >> 24)
		traceID[3] = byte(ms >> 16)
		traceID[4] = byte(ms >> 8)
		traceID[5] = byte(ms)
	}
	if _, err := rand.Read(spanID[:]); err != nil {
		spanID[0] = 0x01
	}

	// Manual hex encoding: 00- (3) + 32 trace + - (1) + 16 span + -01 (3) = 55 bytes
	const hexChars = "0123456789abcdef"
	var buf [55]byte
	// 00-
	buf[0], buf[1], buf[2] = '0', '0', '-'
	// trace-id (16 bytes → 32 hex chars)
	for i, j := 0, 3; i < 16; i++ {
		buf[j] = hexChars[traceID[i]>>4]
		buf[j+1] = hexChars[traceID[i]&0xF]
		j += 2
	}
	// -
	buf[35] = '-'
	// span-id (8 bytes → 16 hex chars)
	for i, j := 0, 36; i < 8; i++ {
		buf[j] = hexChars[spanID[i]>>4]
		buf[j+1] = hexChars[spanID[i]&0xF]
		j += 2
	}
	// -01
	buf[52], buf[53], buf[54] = '-', '0', '1'
	return string(buf[:])
}

// wsOffHintEvery spaces the "WebSocket is off" hint per domain.
const wsOffHintEvery = 10 * time.Minute

// hintWebSocketOff logs, at most once per wsOffHintEvery per domain, that an
// Upgrade: websocket request was proxied as plain HTTP because the domain's
// proxy.websocket is off. Upstreams then usually answer 400 and the app fails
// at runtime with nothing in the log saying why (#136).
func (h *Handler) hintWebSocketOff(host string) {
	if h.logger == nil {
		return
	}
	now := time.Now()
	if v, ok := h.wsOffHinted.Load(host); ok {
		if last, _ := v.(time.Time); now.Sub(last) < wsOffHintEvery {
			return
		}
	}
	h.wsOffHinted.Store(host, now)
	h.logger.Warn("WebSocket upgrade proxied as plain HTTP: proxy.websocket is off for this domain; enable WebSocket in the domain's proxy settings if the app needs it", "host", host)
}

// IsWebSocketUpgrade checks if the request is a WebSocket upgrade.
func IsWebSocketUpgrade(r *http.Request) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	for _, value := range r.Header.Values("Connection") {
		for _, token := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}
	return false
}

// serveWebSocket tunnels a WebSocket connection by hijacking the client
// connection and establishing a raw TCP connection to the backend. Both
// directions are piped concurrently until one side closes.
type websocketDialOptions struct {
	insecureSkipVerify bool
	allowPrivate       bool
}

func (h *Handler) serveWebSocket(ctx *router.RequestContext, backend *Backend) {
	h.serveWebSocketWithOptions(ctx, backend, websocketDialOptions{})
}

func (h *Handler) serveWebSocketWithOptions(ctx *router.RequestContext, backend *Backend, options websocketDialOptions) {
	if !h.tryWebSocket(ctx, backend, options) {
		ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway")
	}
}

// serveWebSocketPool tunnels to the balancer's choice or, when that backend
// cannot be connected to, to the next one, as ordinary requests do: nothing has
// been sent to it yet (F73196).
func (h *Handler) serveWebSocketPool(ctx *router.RequestContext, domain *config.Domain, backends []*Backend, balancer Balancer) {
	backend := balancer.Select(backends, ctx.Request)
	if backend == nil {
		ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway — no backend selected")
		return
	}
	retries := domain.Proxy.MaxRetries
	if retries <= 0 {
		retries = 2
	}
	tried := make(map[*Backend]bool)
	for attempt := 0; backend != nil && attempt <= retries && ctx.Request.Context().Err() == nil; attempt++ {
		if err := proxyUpstreamSafetyCheck(domain, backend.URL.String()); err != nil {
			h.logger.Warn("websocket proxy SSRF blocked", "upstream", backend.URL.String(), "error", err)
			ctx.Response.Error(http.StatusForbidden, "403 Forbidden — upstream blocked (SSRF protection)")
			return
		}
		if !ctx.Response.CanHijack() {
			// Not worth a handshake with the backend: the tunnel cannot be set up.
			ctx.Response.Error(http.StatusInternalServerError, "WebSocket hijack not supported")
			return
		}
		if h.tryWebSocket(ctx, backend, websocketDialOptions{
			insecureSkipVerify: domain.Proxy.InsecureSkipVerify,
			allowPrivate:       domain.Proxy.AllowPrivateUpstreams,
		}) {
			return
		}
		tried[backend] = true
		backend = nil
		for _, b := range backends {
			if !tried[b] {
				backend = b
				break
			}
		}
	}
	ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway")
}

// tryWebSocket connects to backend and serves the request through it. It
// reports false, having written nothing, when the connection failed.
//
// The client's connection is taken over only once the backend has switched
// protocols: every other outcome is an ordinary response with its own status,
// which the statistics, the log and the circuit breaker saw as a 200 (F73192).
func (h *Handler) tryWebSocket(ctx *router.RequestContext, backend *Backend, options websocketDialOptions) bool {
	// A tunnel is a connection for as long as the session lasts: count it like
	// the HTTP path does, or least_conn and the per-backend stats see a backend
	// that carries thousands of sockets as idle (F34600).
	backend.ActiveConns.Add(1)
	backend.TotalReqs.Add(1)
	defer backend.ActiveConns.Add(-1)
	ctx.Upstream = backend.URL.String()

	// Connect to upstream
	backendAddr := websocketBackendAddress(backend.URL)

	reqID := ctx.Request.Header.Get("X-Request-ID")

	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: config.ProxyDialControl(options.allowPrivate),
	}
	upstreamConn, err := dialer.DialContext(ctx.Request.Context(), "tcp", backendAddr)
	if err != nil {
		backend.TotalFails.Add(1)
		h.logger.Error("websocket upstream connect failed", "backend", backendAddr, "request_id", reqID, "error", err)
		return false
	}
	if backend.URL.Scheme == "https" || backend.URL.Scheme == "wss" {
		tlsConn := tls.Client(upstreamConn, &tls.Config{
			ServerName:         backend.URL.Hostname(),
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: options.insecureSkipVerify, // #nosec G402 -- explicit per-domain operator opt-in
		})
		handshakeCtx, cancel := context.WithTimeout(ctx.Request.Context(), 5*time.Second)
		err = tlsConn.HandshakeContext(handshakeCtx)
		cancel()
		if err != nil {
			backend.TotalFails.Add(1)
			h.logger.Error("websocket upstream TLS handshake failed", "backend", backendAddr, "request_id", reqID, "error", err)
			upstreamConn.Close()
			return false
		}
		upstreamConn = tlsConn
	}

	// Forward the original HTTP request (including Upgrade headers) to the backend.
	// RawPath preserves the original percent-encoding in RequestURI().
	upstreamURL := *backend.URL
	upstreamURL.Path = ctx.Request.URL.Path
	upstreamURL.RawPath = ctx.Request.URL.RawPath
	upstreamURL.RawQuery = ctx.Request.URL.RawQuery

	// Write the request line
	reqLine := ctx.Request.Method + " " + upstreamURL.RequestURI() + " HTTP/1.1\r\n"
	upstreamConn.Write([]byte(reqLine))

	// Write headers (including Upgrade and Connection). Skip every
	// client-supplied forwarded header so we can set authoritative values
	// below — the same set the HTTP reverse-proxy path overwrites via
	// Header.Set. Leaving X-Forwarded-Proto / X-Forwarded-Host in would let a
	// client claim https (or an arbitrary host) on a plain-HTTP upgrade, and
	// backends that trust those headers (PHP's HTTP_X_FORWARDED_PROTO) would
	// be misled.
	//
	// The hop-by-hop headers are laundered like the HTTP path does, then the
	// handshake's own Connection/Upgrade pair is rewritten: forwarding the
	// client's Connection verbatim let it name X-Forwarded-For / X-Real-IP so a
	// backend that honours Connection dropped the authoritative values written
	// below, and passed Proxy-Authorization, Keep-Alive and Te through (F7505).
	hdr := ctx.Request.Header.Clone()
	upgradeValue := hdr.Get("Upgrade")
	removeHopByHop(hdr)
	for key, vals := range hdr {
		lk := strings.ToLower(key)
		if lk == "x-forwarded-for" || lk == "x-real-ip" ||
			lk == "x-forwarded-proto" || lk == "x-forwarded-host" ||
			isClientForwardedHeader(key) {
			continue
		}
		for _, v := range vals {
			upstreamConn.Write([]byte(key + ": " + v + "\r\n"))
		}
	}
	upstreamConn.Write([]byte("Connection: Upgrade\r\n"))
	upstreamConn.Write([]byte("Upgrade: " + upgradeValue + "\r\n"))
	// Add proxy headers
	fwdIP := resolvedClientIP(ctx)
	upstreamConn.Write([]byte("X-Forwarded-For: " + fwdIP + "\r\n"))
	upstreamConn.Write([]byte("X-Real-IP: " + fwdIP + "\r\n"))
	upstreamConn.Write([]byte("X-Forwarded-Proto: " + forwardedProto(ctx) + "\r\n"))
	upstreamConn.Write([]byte("X-Forwarded-Host: " + ctx.Request.Host + "\r\n"))
	upstreamConn.Write([]byte("Host: " + ctx.Request.Host + "\r\n"))
	upstreamConn.Write([]byte("\r\n"))

	// Tunnel only after the backend has actually switched protocols. If it
	// answers anything but 101 the connection is still plain keep-alive
	// HTTP, and piping it raw would let the client send further requests
	// straight to the backend, past every check UWAS applies in front of
	// the proxy. Relay that response with Connection: close and stop.
	upstreamReader := bufio.NewReader(upstreamConn)
	_ = upstreamConn.SetReadDeadline(time.Now().Add(websocketUpgradeTimeout))
	head, status, err := readUpgradeResponseHead(upstreamReader)
	if err != nil {
		backend.TotalFails.Add(1)
		h.logger.Error("websocket upstream handshake response invalid", "backend", backendAddr, "request_id", reqID, "error", err)
		upstreamConn.Close()
		ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway")
		return true
	}
	if status != http.StatusSwitchingProtocols {
		defer upstreamConn.Close()
		resp, err := http.ReadResponse(bufio.NewReader(io.MultiReader(bytes.NewReader(head), upstreamReader)), ctx.Request)
		if err != nil {
			ctx.Response.Error(http.StatusBadGateway, "502 Bad Gateway")
			return true
		}
		defer resp.Body.Close()
		copyResponseHeaders(ctx, resp.Header, backend)
		ctx.Response.Header().Set("Connection", "close")
		ctx.Response.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(ctx.Response, resp.Body)
		return true
	}
	_ = upstreamConn.SetReadDeadline(time.Time{})

	// Hijack the client connection (ResponseWriter implements Hijack)
	clientConn, clientBuf, err := ctx.Response.Hijack()
	if err != nil {
		h.logger.Error("websocket hijack failed", "error", err)
		upstreamConn.Close()
		ctx.Response.Error(http.StatusInternalServerError, "WebSocket hijack not supported")
		return true
	}
	if _, err := clientConn.Write(head); err != nil {
		upstreamConn.Close()
		clientConn.Close()
		return true
	}

	// Bidirectional copy with WaitGroup for graceful shutdown on error.
	// sync.Once guarantees that closeBoth only fires once — closing a net.Conn
	// twice is technically safe in stdlib, but the Once also avoids racing
	// SetDeadline calls and gives us a clean place to bound the *other*
	// direction's blocked Read when one side returns without closing the TCP
	// layer cleanly (e.g. half-open / load-balancer idle timeout).
	var (
		wg      sync.WaitGroup
		closeMu sync.Once
	)
	wg.Add(2)

	closeBoth := func() {
		closeMu.Do(func() {
			// A near-immediate read deadline kicks any goroutine blocked in
			// io.Copy out of its Read() so we never wedge on a half-closed
			// peer. Close() then completes the teardown.
			now := time.Now()
			_ = clientConn.SetDeadline(now)
			_ = upstreamConn.SetDeadline(now)
			clientConn.Close()
			upstreamConn.Close()
		})
	}

	go func() {
		defer wg.Done()
		defer closeBoth()
		if _, err := io.Copy(upstreamConn, clientBuf); err != nil {
			h.logger.Debug("websocket client→backend copy error", "request_id", reqID, "error", err)
		}
	}()

	go func() {
		defer wg.Done()
		defer closeBoth()
		if _, err := io.Copy(clientConn, upstreamReader); err != nil {
			h.logger.Debug("websocket backend→client copy error", "request_id", reqID, "error", err)
		}
	}()

	// Wait for both directions to finish
	wg.Wait()
	h.logger.Debug("websocket connection closed", "backend", backendAddr, "request_id", reqID, "path", ctx.Request.URL.Path)
	return true
}

// websocketUpgradeTimeout bounds how long the backend may take to answer the
// upgrade request (matches the HTTP path's default ResponseHeaderTimeout).
const websocketUpgradeTimeout = 30 * time.Second

// maxUpgradeResponseHead caps the backend's upgrade response head.
const maxUpgradeResponseHead = 64 << 10

// readUpgradeResponseHead skips interim responses such as 103 Early Hints.
// Only 101 or a final response decides the handshake. All heads share the cap.
func readUpgradeResponseHead(br *bufio.Reader) ([]byte, int, error) {
	remaining := maxUpgradeResponseHead
	for {
		head, code, err := readUpgradeHead(br, remaining)
		if err != nil || code == http.StatusSwitchingProtocols || code >= 200 {
			return head, code, err
		}
		remaining -= len(head)
	}
}

func readUpgradeHead(br *bufio.Reader, limit int) ([]byte, int, error) {
	var head []byte
	// midLine is set when the previous read filled the reader's buffer without
	// reaching a newline: the next read then continues that header line, so a
	// lone "\r\n" in it ends the line, not the head.
	midLine := false
	for {
		line, err := br.ReadSlice('\n')
		head = append(head, line...)
		// A header line longer than the reader's buffer comes back in pieces
		// with bufio.ErrBufferFull; the head is bounded as a whole below.
		if err != nil && err != bufio.ErrBufferFull {
			return nil, 0, err
		}
		if len(head) > limit {
			return nil, 0, errors.New("upgrade response head too large")
		}
		if err == bufio.ErrBufferFull {
			midLine = true
			continue
		}
		wasMidLine := midLine
		midLine = false
		if l := len(line); !wasMidLine && (l == 1 || (l == 2 && line[0] == '\r')) {
			if len(head) == l {
				return nil, 0, errors.New("empty upgrade response")
			}
			break
		}
	}
	statusLine, _, _ := strings.Cut(string(head), "\n")
	fields := strings.Fields(statusLine)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return nil, 0, errors.New("malformed upgrade response status line")
	}
	code, err := strconv.Atoi(fields[1])
	if err != nil || code < 100 || code > 999 {
		return nil, 0, errors.New("malformed upgrade response status code")
	}
	return head, code, nil
}

func websocketBackendAddress(backendURL *url.URL) string {
	if backendURL.Port() != "" {
		return backendURL.Host
	}
	port := "80"
	if backendURL.Scheme == "https" || backendURL.Scheme == "wss" {
		port = "443"
	}
	return net.JoinHostPort(backendURL.Hostname(), port)
}
