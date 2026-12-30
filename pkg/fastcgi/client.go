package fastcgi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"strconv"
	"sync"
	"time"
)

// Buffer pools — eliminate ~72 KB of per-request allocation (4 KB bufio
// writer + 64 KB stdin buffer + 4 KB bufio reader) on the hot PHP path.
// Response is NOT pooled because it is returned to the caller.
var (
	bufWriterPool = sync.Pool{
		New: func() any { return bufio.NewWriterSize(io.Discard, 4096) },
	}
	bufReaderPool = sync.Pool{
		New: func() any { return bufio.NewReaderSize(nil, 4096) },
	}
	stdinBufPool = sync.Pool{
		New: func() any { b := make([]byte, maxContentLength); return &b },
	}
)

// ErrResponseTooLarge is returned by Execute when the peer sends more
// stdout/stderr than the pool's MaxResponseBytes. The connection is
// discarded: everything after the cap is unread garbage.
var ErrResponseTooLarge = errors.New("fastcgi: response exceeds size limit")

// ErrRequestRejected is returned by Execute when the peer answers with an
// FCGI_END_REQUEST whose protocolStatus is not FCGI_REQUEST_COMPLETE
// (CANT_MPX_CONN, OVERLOADED, UNKNOWN_ROLE): the application never ran the
// request, so an empty response is not a result.
var ErrRequestRejected = errors.New("fastcgi: request rejected by peer")

// ErrStaleConn marks an Execute failure on a connection reused from the idle
// pool before any response record arrived — the signature of a peer that
// closed the connection while it sat idle. Only such failures are safe to
// retry: on a fresh connection, or once the peer has answered, the request
// was delivered and may already have run.
var ErrStaleConn = errors.New("fastcgi: stale pooled connection")

// Client sends requests to a FastCGI server via a connection pool.
type Client struct {
	pool *Pool
}

// NewClient creates a FastCGI client with the given pool config.
func NewClient(cfg PoolConfig) *Client {
	return &Client{
		pool: NewPool(cfg),
	}
}

// Response holds the raw stdout/stderr output from FastCGI.
type Response struct {
	stdout    bytes.Buffer
	stderr    bytes.Buffer
	AppStatus uint32
}

// Execute sends a FastCGI request and returns the response.
func (c *Client) Execute(ctx context.Context, env map[string]string, stdin io.Reader) (*Response, error) {
	return c.ExecuteLimit(ctx, env, stdin, 0)
}

// ExecuteLimit is Execute with a response size limit for this request; 0 or
// less means the pool's MaxResponseBytes.
func (c *Client) ExecuteLimit(ctx context.Context, env map[string]string, stdin io.Reader, maxResponseBytes int64) (_ *Response, err error) {
	if maxResponseBytes <= 0 {
		maxResponseBytes = c.pool.maxResponseBytes
	}
	cn, err := c.pool.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("get connection: %w", err)
	}

	gotRecord := false
	defer func() {
		if err != nil && cn.reused && !gotRecord && ctx.Err() == nil {
			err = fmt.Errorf("%w: %w", err, ErrStaleConn)
		}
	}()

	// Track whether the connection is healthy for deferred cleanup decision.
	// If broken is true, we discard the connection; otherwise return it to pool.
	broken := false
	defer func() {
		if broken {
			c.pool.Discard(cn)
		} else {
			c.pool.Put(cn)
		}
	}()

	// Set read/write deadline to prevent hanging forever
	deadline := time.Now().Add(60 * time.Second)
	if d, ok := ctx.Deadline(); ok {
		deadline = d
	}
	cn.netConn.SetDeadline(deadline)
	// A cancelled context (client gone) must interrupt blocked I/O, not
	// just a deadline. If the interrupt fired, the conn is unusable.
	stopCancel := context.AfterFunc(ctx, func() { cn.netConn.SetDeadline(time.Unix(1, 0)) })
	defer func() {
		if !stopCancel() {
			broken = true
		}
	}()

	// Use a pooled buffered writer (4 KB buffer, Reset to point at the connection).
	bw := bufWriterPool.Get().(*bufio.Writer)
	bw.Reset(cn.netConn)
	requestID := uint16(1)

	// 1. FCGI_BEGIN_REQUEST
	flags := byte(FlagKeepConn)
	if c.pool.noReuse {
		flags = 0 // the worker is free as soon as it has answered
	}
	beginBody := EncodeBeginRequest(RoleResponder, flags)
	if err := WriteRecord(bw, TypeBeginRequest, requestID, beginBody); err != nil {
		broken = true
		return nil, fmt.Errorf("write begin: %w", err)
	}

	// 2. FCGI_PARAMS — split across records of at most maxContentLength bytes.
	// The encoded params are a continuous byte stream that the server
	// reassembles before parsing, so splitting at any byte offset is safe and
	// avoids the uint16 record-length overflow when headers/cookies are large.
	params := EncodeParams(env)
	for len(params) > maxContentLength {
		if err := WriteRecord(bw, TypeParams, requestID, params[:maxContentLength]); err != nil {
			broken = true
			return nil, fmt.Errorf("write params: %w", err)
		}
		params = params[maxContentLength:]
	}
	if len(params) > 0 {
		if err := WriteRecord(bw, TypeParams, requestID, params); err != nil {
			broken = true
			return nil, fmt.Errorf("write params: %w", err)
		}
	}
	// Empty params record signals end of params
	if err := WriteRecord(bw, TypeParams, requestID, nil); err != nil {
		broken = true
		return nil, fmt.Errorf("write params end: %w", err)
	}

	// Params must reach the application before it can answer, even when the
	// body that follows is slow or never fully consumed.
	if err := bw.Flush(); err != nil {
		bufWriterPool.Put(bw)
		broken = true
		return nil, fmt.Errorf("flush: %w", err)
	}

	// 3. FCGI_STDIN (request body), streamed concurrently with reading the
	// response: an application that answers early (or exits) and stops
	// reading its input would otherwise leave this goroutine blocked writing
	// into a full socket until the deadline.
	//
	// The writer goroutine owns bw until it exits: Execute may return while a
	// body reader is still parked in Read (client stalled mid-upload), and
	// must not hand bw back to the pool underneath it.
	writeDone := make(chan error, 1)
	go func() {
		defer bufWriterPool.Put(bw)
		werr := writeStdin(bw, requestID, stdin)
		if werr != nil {
			// Unblock the response reader below.
			cn.netConn.SetDeadline(time.Unix(1, 0))
		}
		writeDone <- werr
	}()
	// joinWriter settles the body writer. Unless it already finished cleanly
	// the connection carries a half-sent request and cannot be reused. A body
	// reader blocked in Read cannot be interrupted, so the wait is bounded by
	// the request context, and callers that already have the answer
	// (wait=false) do not wait at all: the writer notices the closed
	// connection when its Read returns and exits on its own.
	joinWriter := func(wait bool) error {
		select {
		case werr := <-writeDone:
			if werr != nil {
				broken = true
			}
			return werr
		default:
		}
		broken = true
		cn.netConn.SetDeadline(time.Unix(1, 0))
		if !wait {
			return nil
		}
		select {
		case werr := <-writeDone:
			return werr
		case <-ctx.Done():
			return nil
		}
	}

	// 4. Read response records — use pooled buffered reader.
	resp := &Response{}
	br := bufReaderPool.Get().(*bufio.Reader)
	br.Reset(cn.netConn)
	defer bufReaderPool.Put(br)

	for {
		rec, err := ReadRecord(br)
		if err != nil {
			broken = true
			if werr := joinWriter(true); werr != nil {
				return nil, werr
			}
			return nil, fmt.Errorf("read record: %w", err)
		}
		gotRecord = true

		switch rec.Type {
		case TypeStdout:
			if len(rec.Content) > 0 {
				resp.stdout.Write(rec.Content)
			}
		case TypeStderr:
			if len(rec.Content) > 0 {
				resp.stderr.Write(rec.Content)
			}
		case TypeEndRequest:
			if len(rec.Content) >= 4 {
				resp.AppStatus = binary.BigEndian.Uint32(rec.Content[0:4])
			}
			if len(rec.Content) >= 5 && rec.Content[4] != 0 {
				broken = true
				_ = joinWriter(false)
				return nil, fmt.Errorf("%w: protocolStatus %d", ErrRequestRejected, rec.Content[4])
			}
			// An early answer: stop feeding the body and drop the connection.
			_ = joinWriter(false)
			return resp, nil
		}

		// A peer that streams stdout/stderr without ever sending
		// FCGI_END_REQUEST must not be able to buffer the machine out of
		// memory: abort and discard the connection once the buffered
		// response crosses the configured cap.
		if buffered := int64(resp.stdout.Len()) + int64(resp.stderr.Len()); buffered > maxResponseBytes {
			broken = true
			_ = joinWriter(false)
			return nil, fmt.Errorf("fastcgi: response of %d bytes exceeds limit %d: %w", buffered, maxResponseBytes, ErrResponseTooLarge)
		}
	}
}

// writeStdin streams the request body as FCGI_STDIN records and flushes. The
// terminating empty record is sent only after the body reader hit EOF: when
// it fails mid-stream (body limit, client abort) the application must not be
// told the body is complete, so the error is returned and the connection is
// discarded by the caller.
func writeStdin(bw *bufio.Writer, requestID uint16, stdin io.Reader) error {
	if stdin != nil {
		stdinBufPtr := stdinBufPool.Get().(*[]byte)
		defer stdinBufPool.Put(stdinBufPtr)
		buf := *stdinBufPtr
		for {
			n, readErr := stdin.Read(buf)
			if n > 0 {
				if err := WriteRecord(bw, TypeStdin, requestID, buf[:n]); err != nil {
					return fmt.Errorf("write stdin: %w", err)
				}
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				return fmt.Errorf("read stdin: %w", readErr)
			}
		}
	}
	// Empty stdin record signals end of input
	if err := WriteRecord(bw, TypeStdin, requestID, nil); err != nil {
		return fmt.Errorf("write stdin end: %w", err)
	}
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("flush: %w", err)
	}
	return nil
}

// Close shuts down the client and its connection pool.
func (c *Client) Close() {
	c.pool.Close()
}

// Stdout returns the raw stdout output.
func (r *Response) Stdout() []byte {
	return r.stdout.Bytes()
}

// Stderr returns the raw stderr output.
func (r *Response) Stderr() []byte {
	return r.stderr.Bytes()
}

// ParseHTTP parses the FastCGI response as HTTP (status, headers, body).
// PHP-FPM returns: "Status: 200 OK\r\nContent-Type: text/html\r\n\r\n<body>"
func (r *Response) ParseHTTP() (statusCode int, headers http.Header, body io.Reader) {
	// Parse from a snapshot of the buffer rather than draining r.stdout:
	// if header parsing fails, the buffered reader has already consumed up to
	// 4KB, so returning the drained buffer would truncate the body.
	reader := bufio.NewReader(bytes.NewReader(r.stdout.Bytes()))
	tp := textproto.NewReader(reader)

	mimeHeader, err := tp.ReadMIMEHeader()
	if err != nil {
		// Output that ends a header block we cannot parse must not be served:
		// the raw fallback would put its Set-Cookie / Cache-Control lines in a
		// header-less (so cacheable) 200 body. Fail like nginx does (502).
		raw := r.stdout.Bytes()
		if bytes.Contains(raw, []byte("\r\n\r\n")) || bytes.Contains(raw, []byte("\n\n")) {
			return http.StatusBadGateway, http.Header{}, bytes.NewReader(nil)
		}
		// No header block at all: return the full raw stdout as body
		return http.StatusOK, http.Header{}, bytes.NewReader(raw)
	}

	headers = http.Header(mimeHeader)

	explicitStatus := headers.Get("Status") != ""
	// Parse Status header
	if status := headers.Get("Status"); status != "" {
		if len(status) < 3 || len(status) > 3 && status[3] >= '0' && status[3] <= '9' {
			return http.StatusBadGateway, http.Header{}, bytes.NewReader(nil)
		}
		code, err := strconv.Atoi(status[:3])
		if err != nil || code < 100 || code > 999 {
			return http.StatusBadGateway, http.Header{}, bytes.NewReader(nil)
		}
		statusCode = code
		headers.Del("Status")
	}

	if statusCode == 0 {
		statusCode = http.StatusOK
	}

	// If Location header is present but status is 200 (no Status header from PHP),
	// upgrade to 302. PHP-FPM sometimes sends Location without explicit Status header
	// (e.g. wp_redirect uses header("Location: ...") which PHP-CGI wraps as a header
	// but may not include "Status: 302" depending on SAPI behavior).
	// Without this, browsers receive 200 + Location and show a blank page.
	if headers.Get("Location") != "" && statusCode == http.StatusOK && !explicitStatus {
		statusCode = http.StatusFound // 302
	}

	body = reader // remaining bytes = response body
	return
}
