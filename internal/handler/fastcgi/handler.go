package fastcgi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/middleware"
	"github.com/uwaserver/uwas/internal/pathsafe"
	"github.com/uwaserver/uwas/internal/router"
	"github.com/uwaserver/uwas/pkg/fastcgi"
)

// Handler handles PHP requests via FastCGI.
type Handler struct {
	logger  *logger.Logger
	clients sync.Map // fpmAddress → *fastcgi.Client

	// uploadAddrs: normalized FastCGI address → whether php.max_upload may be
	// sent there (see SetDomains). nil until SetDomains is first called.
	uploadAddrs  atomic.Pointer[map[string]bool]
	uploadWarned sync.Map // domain host → true once its dropped max_upload was logged
	normAddrs    sync.Map // raw FastCGI address → normalizeFPMAddr result

	tmpWarned sync.Map               // domain host → true once warnNoTmp ran for it
	warnNoTmp func(host, dir string) // tests replace it
}

func New(log *logger.Logger) *Handler {
	h := &Handler{logger: log}
	h.warnNoTmp = func(host, dir string) {
		h.logger.Error("the site has no temp directory for PHP: file uploads fail and PHP gets request bodies over 16 KB empty; create it, writable for the account PHP runs as",
			"host", host, "dir", dir)
	}
	return h
}

// needsTempFile reports whether PHP stores the request body in a file: uploads,
// and every body of 16 KB or more. A chunked one may be.
func needsTempFile(r *http.Request) bool {
	return r.ContentLength < 0 || r.ContentLength >= 16<<10 || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/")
}

// checkTempDir logs once per site that its .tmp is missing. UWAS creates it for
// the PHP it runs itself and for the system's php-fpm. For PHP in another
// container the account is not known, and without the directory PHP drops the
// body with nothing but a warning in its own log (F73851).
func (h *Handler) checkTempDir(host, docRoot string) {
	if docRoot == "" {
		return
	}
	dir := filepath.Join(docRoot, ".tmp")
	if tmpDirExists(dir) {
		return
	}
	if _, warned := h.tmpWarned.LoadOrStore(host, true); !warned && h.warnNoTmp != nil {
		h.warnNoTmp(host, dir)
	}
}

// Serve processes a PHP request via FastCGI using the domain's configured
// FPM address and env. Equivalent to ServeWith(ctx, domain, domain.PHP.FPMAddress, domain.PHP.Env).
func (h *Handler) Serve(ctx *router.RequestContext, domain *config.Domain) {
	h.ServeWith(ctx, domain, domain.PHP.FPMAddress, domain.PHP.Env)
}

// ServeWith processes a PHP request using an explicit FPM address and env map,
// without mutating the shared *config.Domain. Use this when per-request overrides
// (htaccess PHP env, fallback FPM address) need to be applied without racing other
// concurrent requests to the same domain.
func (h *Handler) ServeWith(ctx *router.RequestContext, domain *config.Domain, fpmAddr string, env map[string]string) {
	if fpmAddr == "" {
		ctx.Response.Error(502, "502 Bad Gateway — no PHP-FPM address configured")
		return
	}
	client := h.getClient(fpmAddr)

	// Split script name and path info using both original URI and resolved path
	scriptName, pathInfo := SplitScriptPath(
		ctx.OriginalURI,
		ctx.ResolvedPath,
		domain.Root,
		domain.PHP.IndexFiles,
	)
	scriptFilename := ScriptFilenameFromResolved(ctx.ResolvedPath, domain.Root, scriptName)

	// Build CGI environment from the explicit env (not domain.PHP.Env, which may be stale)
	cgiEnv := BuildEnv(ctx, scriptFilename, scriptName, pathInfo, env, h.uploadLimitFor(domain, fpmAddr))

	// Forward the request body. A GET or HEAD rarely has one, but when it does
	// CONTENT_LENGTH announces it, so PHP must be able to read it (F72882).
	bodyless := ctx.Request.Method == "GET" || ctx.Request.Method == "HEAD"
	var stdin io.Reader
	if ctx.Request.Body != nil && (!bodyless || ctx.Request.ContentLength != 0) {
		stdin = ctx.Request.Body
		// A chunked upload has no Content-Length, and PHP-FPM sizes the request
		// body from CONTENT_LENGTH, so PHP would see an empty body. Buffer it,
		// as nginx does, so the length can be passed (F1840).
		if ctx.Request.ContentLength < 0 {
			limit := chunkedBodyLimit(domain.PHP.MaxUpload)
			buf, err := io.ReadAll(io.LimitReader(ctx.Request.Body, limit+1))
			if err != nil {
				// Cut off by LimitRequestBody, not broken (F73194).
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					ctx.Response.Error(413, "413 Request Entity Too Large")
					return
				}
				ctx.Response.Error(400, "400 Bad Request")
				return
			}
			if int64(len(buf)) > limit {
				ctx.Response.Error(413, "413 Request Entity Too Large")
				return
			}
			if bodyless && len(buf) == 0 {
				stdin = nil // no body after all; keep the request retriable
			} else {
				cgiEnv["CONTENT_LENGTH"] = strconv.Itoa(len(buf))
				stdin = bytes.NewReader(buf)
			}
		}
	}

	if stdin != nil && needsTempFile(ctx.Request) {
		h.checkTempDir(domain.Host, ctx.DocumentRoot)
	}

	// Use domain's PHP timeout as FastCGI deadline (default 300s in config).
	// This prevents the FastCGI client from timing out before PHP finishes
	// (e.g. image processing, large imports).
	execCtx := ctx.Request.Context()
	if domain.PHP.Timeout.Duration > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(execCtx, domain.PHP.Timeout.Duration)
		defer cancel()
	}

	resp, err := client.ExecuteLimit(execCtx, cgiEnv, stdin, int64(domain.PHP.MaxResponse))
	if err != nil {
		// Retry once for GET/HEAD — stale pooled connections cause immediate read/write errors.
		// PHP-FPM may close idle connections without UWAS noticing.
		// Only retry bodyless requests since request body (stdin) can't be replayed,
		// and only when the failure came from a reused idle connection before any
		// response record: otherwise the request was delivered and the script may
		// already have run (worker killed or crashed), so a retry runs it twice.
		if stdin == nil && errors.Is(err, fastcgi.ErrStaleConn) && isRetriable(err) {
			h.logger.Warn("fastcgi retry on stale connection",
				"host", domain.Host,
				"script", scriptFilename,
				"error", err,
			)
			resp, err = client.ExecuteLimit(execCtx, cgiEnv, nil, int64(domain.PHP.MaxResponse))
		}
		if err != nil {
			h.logger.Error("fastcgi execute failed",
				"host", domain.Host,
				"script", scriptFilename,
				"fpm", fpmAddr,
				"error", err,
			)
			// php.timeout or a location's request_timeout ran out: PHP was
			// reachable, UWAS gave up waiting (F73193). The connection carries
			// the same deadline and may report it before the context does.
			var ne net.Error
			if errors.Is(execCtx.Err(), context.DeadlineExceeded) ||
				(execCtx.Err() == nil && errors.As(err, &ne) && ne.Timeout()) {
				ctx.Response.Error(504, "504 Gateway Timeout")
				return
			}
			if errors.Is(err, fastcgi.ErrResponseTooLarge) {
				h.logger.Warn("PHP response too large; raise php.max_response in the domain's YAML if this is expected", "host", domain.Host)
			}
			ctx.Response.Error(502, "502 Bad Gateway — FastCGI error")
			return
		}
	}

	// Capture stderr for logging (once)
	stderrContent := string(resp.Stderr())
	if stderrContent != "" {
		h.logger.Warn("php stderr",
			"host", domain.Host,
			"script", scriptFilename,
			"stderr", stderrContent,
		)
	}

	// Total stdout length (ParseHTTP reads from a snapshot, not the buffer)
	stdoutLen := len(resp.Stdout())

	// Parse FastCGI response into HTTP status, headers, body
	statusCode, headers, body := resp.ParseHTTP()

	// --- Empty stdout: PHP crashed or FPM returned nothing ---
	if stdoutLen == 0 {
		h.logger.Error("PHP empty response",
			"host", domain.Host, "uri", ctx.Request.RequestURI,
			"script", scriptFilename, "fpm", fpmAddr,
		)
		ctx.Response.Header().Set("Content-Type", "text/html; charset=utf-8")
		ctx.Response.WriteHeader(500)
		ctx.Response.Write([]byte("<h1>500 Internal Server Error</h1>\n<p>PHP returned no output.</p>\n"))
		return
	}

	// --- X-Accel-Redirect / X-Sendfile: serve file instead of PHP body ---
	if served := h.tryServeFile(ctx, domain, headers); served {
		return
	}

	// Read body fully to detect empty HTML responses (WSOD)
	bodyBytes, err := io.ReadAll(body)
	if err != nil {
		h.logger.Warn("fastcgi body read failed",
			"host", domain.Host,
			"script", scriptFilename,
			"error", err,
		)
	}

	// --- WSOD detection: headers present but body empty ---
	// PHP fatal error with display_errors=Off sends headers but no body.
	// Only flag text/html 200 on GET/POST — empty body is normal for:
	//   HEAD, 204 No Content, 302 redirect, DELETE, application/json, etc.
	// Paths that normally return empty bodies — not WSOD
	uri := ctx.Request.URL.Path
	isKnownEmpty := strings.Contains(uri, "wp-cron") ||
		strings.Contains(uri, "admin-ajax") ||
		strings.Contains(uri, "wp-json") ||
		strings.Contains(uri, "heartbeat") ||
		strings.HasSuffix(uri, "/xmlrpc.php")

	isWSOD := len(bodyBytes) == 0 &&
		statusCode == 200 &&
		(ctx.Request.Method == "GET" || ctx.Request.Method == "POST") &&
		strings.Contains(headers.Get("Content-Type"), "text/html") &&
		headers.Get("Location") == "" && // Location present = redirect, not WSOD
		!isKnownEmpty

	if isWSOD {
		h.logger.Error("PHP WSOD: headers but no body",
			"host", domain.Host, "uri", ctx.Request.RequestURI,
			"script", scriptFilename, "fpm", fpmAddr,
		)
		ctx.Response.Header().Set("Content-Type", "text/html; charset=utf-8")
		ctx.Response.WriteHeader(500)
		ctx.Response.Write([]byte("<h1>500 Internal Server Error</h1>\n"))
		ctx.Response.Write([]byte("<p>PHP returned headers but no content. Fatal error with display_errors=Off.</p>\n"))
		ctx.Response.Write([]byte("<p>Check: <code>tail -50 /var/log/php*.log</code></p>\n"))
		return
	}

	// --- Forward response to client ---
	// Remove hop-by-hop headers that PHP should not control.
	// Content-Length from PHP conflicts with gzip middleware (compressed size differs).
	// Transfer-Encoding is managed by Go's HTTP stack.
	// Status was already parsed and removed by ParseHTTP.
	headers.Del("Content-Length")
	headers.Del("Transfer-Encoding")
	headers.Del("Connection")

	copyHeaders(ctx.Response.Header(), headers)
	ctx.Response.WriteHeader(statusCode)
	if len(bodyBytes) > 0 {
		ctx.Response.Write(bodyBytes)
	}
}

// copyHeaders adds the headers PHP sent to the response. CORS headers replace
// the ones the domain's cors settings put there, as on a proxied site: browsers
// refuse a response with two Access-Control-Allow-Origin values (F73064). UWAS's
// default security headers give way too: two different X-Frame-Options make a
// browser refuse to frame a page whose script allows it (F73396).
func copyHeaders(dst, src http.Header) {
	for key, vals := range src {
		if strings.HasPrefix(http.CanonicalHeaderKey(key), "Access-Control-") || middleware.IsDefaultSecurityHeader(key, dst.Values(key)) {
			dst.Del(key)
		}
		for _, v := range vals {
			dst.Add(key, v)
		}
	}
}

// tryServeFile handles X-Accel-Redirect and X-Sendfile headers.
// Returns true if a file was served (caller should return).
func (h *Handler) tryServeFile(ctx *router.RequestContext, domain *config.Domain, headers http.Header) bool {
	var filePath string
	isAccel := false
	if accel := headers.Get("X-Accel-Redirect"); accel != "" {
		headers.Del("X-Accel-Redirect")
		filePath = accelFilePath(domain.Root, accel)
		isAccel = true
	} else if sendfile := headers.Get("X-Sendfile"); sendfile != "" {
		headers.Del("X-Sendfile")
		filePath = sendfile
	}
	if filePath == "" {
		return false
	}

	// Normalize and validate: reject actual path traversal (..) even after Clean().
	// Note: Clean() normalizes slash style (C:/ → C:\) on Windows, so we only
	// block when Clean adds or removes path components (not just style change).
	cleanPath := filepath.Clean(filePath)
	if hasDotDotElement(cleanPath) || filepath.IsAbs(filePath) != filepath.IsAbs(cleanPath) {
		h.logger.Warn("x-sendfile path traversal attempt blocked",
			"host", domain.Host,
			"path", filePath,
			"cleaned", cleanPath,
		)
		return false
	}

	// The base the path was validated against, so the opened file can be
	// confirmed against it again (F7210).
	allowedBase := domain.Root
	// X-Accel-Redirect is always relative to domain.Root (already joined above).
	// X-Sendfile is an absolute path — validate against domain.Root + InternalAliases.
	if isAccel {
		// Validate against domain.Root.
		if !pathsafe.IsWithinBase(domain.Root, cleanPath) || !pathsafe.IsWithinBaseResolved(domain.Root, cleanPath) {
			return false
		}
	} else {
		// For X-Sendfile, check against all allowed bases: domain.Root + InternalAliases.
		allowedBases := []string{domain.Root}
		allowedBases = append(allowedBases, domain.InternalAliases...)
		allowed := false
		for _, base := range allowedBases {
			if pathsafe.IsWithinBase(base, cleanPath) && pathsafe.IsWithinBaseResolved(base, cleanPath) {
				allowed = true
				allowedBase = base
				break
			}
		}
		if !allowed {
			h.logger.Warn("x-sendfile path outside allowed roots",
				"host", domain.Host,
				"path", cleanPath,
			)
			return false
		}
	}

	// Only a regular file is served, as the static handler does. Checked
	// before the open because opening a FIFO blocks until a writer appears,
	// and a tenant's PHP can create one (F26100).
	if pre, err := os.Stat(cleanPath); err != nil || !pre.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return false // fall through to normal response
	}
	defer f.Close()
	// The check above ran before the open; the PHP script that named this file
	// can swap it for a symlink in between and have a file outside the allowed
	// roots served (F7210).
	if !pathsafe.OpenedWithin(allowedBase, cleanPath, f) {
		h.logger.Warn("x-sendfile path changed after validation",
			"host", domain.Host,
			"path", cleanPath,
		)
		return false
	}

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}

	copyHeaders(ctx.Response.Header(), headers)
	http.ServeContent(ctx.Response, ctx.Request, info.Name(), info.ModTime(), f)
	return true
}

// accelFilePath maps an X-Accel-Redirect value to a file under root. The value
// is a URI, as nginx treats it: its query string is not part of the path and
// %XX escapes are decoded, so "/my%20file.pdf?dl=1" names "my file.pdf". The
// decoded path is joined to root through filepath.Clean("/"+...), so ".."
// that decoding reveals cannot climb out; the caller still checks containment.
// A value that does not decode cleanly, or whose decoded name no file answers
// to, keeps its literal reading, so a file whose name really contains "%20" is
// still reachable (F48601).
func accelFilePath(root, accel string) string {
	literal := filepath.Join(root, filepath.Clean("/"+accel))
	uri, _, _ := strings.Cut(accel, "?")
	dec, err := url.PathUnescape(uri)
	if err != nil || hasControlChar(dec) {
		return literal
	}
	decoded := filepath.Join(root, filepath.Clean("/"+dec))
	if decoded == literal {
		return literal
	}
	if _, err := os.Stat(decoded); err == nil {
		return decoded
	}
	return literal
}

// hasDotDotElement reports whether p has a ".." path element. A file name that
// only contains two dots ("report..pdf") is not traversal (F20201).
func hasDotDotElement(p string) bool {
	for _, el := range strings.Split(filepath.ToSlash(p), "/") {
		if el == ".." {
			return true
		}
	}
	return false
}

func (h *Handler) getClient(address string) *fastcgi.Client {
	if v, ok := h.clients.Load(address); ok {
		return v.(*fastcgi.Client)
	}

	client := fastcgi.NewClient(fastcgi.PoolConfig{
		Address: address,
		MaxIdle: 10,
		MaxOpen: 64,
		// As nginx does by default. With kept connections, requests beyond
		// pm.max_children (5 by default) hung until an idle one expired, 30
		// seconds later (F73850).
		NoReuse: true,
	})

	actual, _ := h.clients.LoadOrStore(address, client)
	return actual.(*fastcgi.Client)
}

// isRetriable returns true for errors caused by stale/broken pooled connections
// that would succeed on a fresh connection. These are typically read/write errors
// on a connection that PHP-FPM closed while idle in the pool.
func isRetriable(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "read record:") ||
		strings.Contains(msg, "write begin:") ||
		strings.Contains(msg, "write params:") ||
		strings.Contains(msg, "flush:") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "EOF")
}

// chunkedBodyLimit bounds how much of a chunked request body is buffered to
// learn its length: PHP's post_max_size headroom over the configured upload
// limit (see uploadLimitDirectives), or 64 MiB when none is configured.
func chunkedBodyLimit(maxUpload config.ByteSize) int64 {
	if maxUpload > 0 {
		return int64(maxUpload + config.MB)
	}
	return 64 << 20
}
