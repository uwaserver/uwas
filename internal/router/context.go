package router

import (
	"crypto/rand"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

type RequestContext struct {
	// Identity
	idCached  string   // lazily computed string form of idBytes
	idBytes   [16]byte // raw UUID bytes — avoids string alloc on hot path
	StartTime time.Time

	// HTTP
	Request  *http.Request
	Response *ResponseWriter

	// Routing
	VHostName  string
	RemoteIP   string
	RemotePort string
	ServerPort string
	IsHTTPS    bool

	// Path Resolution
	OriginalURI  string // use OriginalURI() method for lazy computation
	RewrittenURI string
	DocumentRoot string
	ResolvedPath string
	FileInfo     os.FileInfo // populated by ResolveRequest to avoid redundant stat
	// NoFollowSymlinks is set when an "Options -FollowSymLinks" governs the
	// resolved file, so handlers that open sibling files (pre-compressed
	// variants) refuse symbolic links too.
	NoFollowSymlinks bool
	ScriptName       string
	PathInfo         string

	// State
	CacheStatus    string
	Upstream       string
	PHPEnvOverride map[string]string // htaccess-derived PHP_VALUE override (per-request, not mutated on domain)
	IndexFiles     []string          // htaccess-derived DirectoryIndex order (per-request, not mutated on domain)
	// HeaderVariant tells which conditional .htaccess Header rules (env=, expr=)
	// hold for this request; empty without any. Stored responses carry the
	// effect of those rules, so it is part of the cache key.
	HeaderVariant string

	// Metrics
	BytesSent int64
	Duration  time.Duration
	TTFBDur   time.Duration
}

var contextPool = sync.Pool{
	New: func() any {
		return &RequestContext{}
	},
}

func AcquireContext(w http.ResponseWriter, r *http.Request) *RequestContext {
	ctx := contextPool.Get().(*RequestContext)
	// Zero the entire struct to prevent data leaking between pooled uses.
	*ctx = RequestContext{}
	generateIDBytes(&ctx.idBytes)
	ctx.StartTime = time.Now()
	ctx.Request = r
	ctx.Response = NewResponseWriter(w)
	ctx.OriginalURI = r.URL.RequestURI()
	return ctx
}

func ReleaseContext(ctx *RequestContext) {
	ReleaseResponseWriter(ctx.Response)
	ctx.Request = nil
	ctx.Response = nil
	contextPool.Put(ctx)
}

// ID returns ctx's ID as a string. Provided for API compatibility; code that
// accesses ctx.ID directly should be updated to call ctx.RequestContextID().
func (ctx *RequestContext) ID() string {
	return ctx.RequestContextID()
}

// RequestContextID returns ctx's ID as a string, lazily computed on first call
// and cached for subsequent accesses. Saves 1 alloc/req vs storing ID as string
// directly (string([16]byte) always heap-allocates).
func (ctx *RequestContext) RequestContextID() string {
	if ctx.idCached == "" && ctx.idBytes != [16]byte{} {
		const hex = "0123456789abcdef"
		var sb [36]byte
		for i, j := 0, 0; i < 16; i++ {
			if i == 4 || i == 6 || i == 8 || i == 10 {
				sb[j] = '-'
				j++
			}
			sb[j] = hex[ctx.idBytes[i]>>4]
			sb[j+1] = hex[ctx.idBytes[i]&0xF]
			j += 2
		}
		ctx.idCached = string(sb[:])
	}
	return ctx.idCached
}

// generateIDBytes writes a UUID v7-like ID into buf.
func generateIDBytes(buf *[16]byte) {
	ms := uint64(time.Now().UnixMilli())
	buf[0] = byte(ms >> 40)
	buf[1] = byte(ms >> 32)
	buf[2] = byte(ms >> 24)
	buf[3] = byte(ms >> 16)
	buf[4] = byte(ms >> 8)
	buf[5] = byte(ms)
	// crypto/rand.Read terminates the process on entropy failure in current Go
	// releases, which made the fallback below unreachable. Reading Reader
	// directly preserves the error path and keeps request handling alive.
	if _, err := io.ReadFull(rand.Reader, buf[6:]); err != nil {
		// Fallback to /dev/urandom on entropy failure
		f, fErr := os.Open("/dev/urandom")
		if fErr != nil {
			return // Leave buffer partially uninitialized — request will still be processed
		}
		defer f.Close()
		if _, readErr := io.ReadFull(f, buf[6:]); readErr != nil {
			return // Best-effort; partial randomness still acceptable
		}
	}
	// Set version (7) and variant (RFC 9562)
	buf[6] = (buf[6] & 0x0F) | 0x70
	buf[8] = (buf[8] & 0x3F) | 0x80
}
