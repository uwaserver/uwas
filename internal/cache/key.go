package cache

import (
	"hash/fnv"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// stackParamsCap bounds the stack-allocated params array used by
// writeSortedQuery. 16 covers 99%+ of real-world query strings; longer
// queries fall back to a heap slice.
const stackParamsCap = 16

// pool for strings.Builder to reduce allocations.
var builderPool = sync.Pool{
	New: func() interface{} {
		b := new(strings.Builder)
		return b
	},
}

// GenerateKey creates a cache key from the request.
// The key is the full canonical string (method|host|path|query|vary) so that
// collisions are impossible. The FNV-1a hash is only used for disk sharding
// via HashKey.
//
// Host is normalized: lowercase + port stripped to ensure Example.com:80
// and example.com produce the same cache key.
func GenerateKey(r *http.Request, varyHeaders []string) string {
	return generateKey(r, varyHeaders, true)
}

// GenerateKeyWithoutQuery builds the key with the query string left out, so
// requests that differ only in their query share one cache entry. This is
// what global.cache.vary_by_query: false asks for.
func GenerateKeyWithoutQuery(r *http.Request, varyHeaders []string) string {
	return generateKey(r, varyHeaders, false)
}

// NormalizeHost canonicalizes a Host header for cache use: lowercase, port
// stripped. Bracketed IPv6 literals contain colons, so only strip after the
// closing bracket for those.
//
// Cache keys and the implicit site: purge tag both go through here. That is
// the point: if the two normalized differently, a purge would look for a tag
// no store ever wrote.
func NormalizeHost(host string) string {
	if strings.HasPrefix(host, "[") {
		if idx := strings.LastIndex(host, "]"); idx != -1 {
			host = host[:idx+1]
		}
	} else if idx := strings.LastIndex(host, ":"); idx != -1 {
		host = host[:idx]
	}
	// The router trims the absolute-form dot ("example.com." routes to the
	// "example.com" domain), so the key and the site: tag must too, or a
	// per-domain purge misses entries stored under the dotted Host (F2320).
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// SiteTag is the tag every cached entry carries identifying the domain that
// produced it. A per-domain purge resolves to this tag, so purging by host
// needs no cooperation from the caller and no per-domain config.
func SiteTag(host string) string {
	return "site:" + NormalizeHost(host)
}

func generateKey(r *http.Request, varyHeaders []string, varyByQuery bool) string {
	b := builderPool.Get().(*strings.Builder)
	b.Reset()

	host := NormalizeHost(r.Host)

	// Pre-allocate based on typical URL lengths
	b.Grow(300 + len(r.URL.RawQuery) + len(host) + len(r.URL.Path))

	// Every component is length-prefixed: boundaries are determined by the
	// parsed lengths, not by scanning for a delimiter. The previous '|'
	// scheme was injective only while no component contained '|' — but the
	// decoded path (%7C), the raw query, and vary-header values all legally
	// can, letting two distinct requests share one key (e.g. /p?x| and
	// /p%7Cx both produced GET|http|h|/p|x|) so the cache served one URL's
	// content for the other.
	writeKeyPart := func(s string) {
		b.WriteString(strconv.Itoa(len(s)))
		b.WriteByte(':')
		b.WriteString(s)
	}

	writeKeyPart(r.Method)
	if r.TLS != nil {
		writeKeyPart("https")
	} else {
		writeKeyPart("http")
	}
	writeKeyPart(host)
	// Preserve encoded separators that upstream handlers can distinguish.
	writeKeyPart(r.URL.EscapedPath())

	// Sorted query params for consistency (key=a&b and key=b&a → same key).
	if varyByQuery && r.URL.RawQuery != "" {
		// Sorting only permutes bytes, so the prefix length equals the raw
		// query length regardless of parameter order.
		b.WriteString(strconv.Itoa(len(r.URL.RawQuery)))
		b.WriteByte(':')
		writeSortedQuery(b, r.URL.RawQuery)
	} else if varyByQuery && r.URL.ForceQuery {
		// Reserve a second zero-length encoding for a trailing '?'. Normal
		// lengths never have a leading zero, and absent queries keep "0:".
		b.WriteString("00:")
	} else {
		b.WriteString("0:")
	}

	// Vary headers
	for _, name := range varyHeaders {
		writeKeyPart(name)
		if strings.EqualFold(name, "Accept-Encoding") {
			writeKeyPart(acceptEncodingClass(r.Header.Get(name)))
			continue
		}
		writeKeyPart(varyValue(r.Header, name))
	}

	// Copy the string before returning the Builder to the pool.
	// strings.Builder.String() shares the internal buffer — if we pool the
	// Builder, a concurrent Get+WriteString would overwrite the returned
	// string's backing array.
	result := strings.Clone(b.String())
	builderPool.Put(b)
	return result
}

// varyValue is a request header's whole field value for the key: a header sent
// on several lines means the same as one line with the values joined (RFC 9110
// section 5.3), and the backend sees all of them (F72872).
func varyValue(h http.Header, name string) string {
	return strings.Join(h.Values(name), ", ")
}

// acceptEncodingClass reduces an Accept-Encoding value to the coding the
// compression middleware would pick ("br", "gzip", or "" for identity).
// Cached bodies are stored uncompressed and encoded per hit, so the spelling
// of the header cannot change what is stored; keying on it verbatim let one
// client mint an unbounded number of copies of a page ("gzip, x1", "gzip,
// x2", ...), each a miss, evicting everyone else's entries (F60300).
func acceptEncodingClass(header string) string {
	if header == "" {
		return ""
	}
	if codingAccepted(header, "br") {
		return "br"
	}
	if codingAccepted(header, "gzip") {
		return "gzip"
	}
	return ""
}

// codingAccepted reports whether header accepts coding with a non-zero
// q-value, the same rule the compression middleware applies.
func codingAccepted(header, coding string) bool {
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
				if len(p) >= 2 && (p[0] == 'q' || p[0] == 'Q') && p[1] == '=' {
					if f, err := strconv.ParseFloat(strings.TrimSpace(p[2:]), 64); err == nil {
						q = f
					}
				}
			}
		}
		if strings.EqualFold(name, coding) {
			return q > 0
		}
	}
	return false
}

// paramName is the decoded name, so encoded aliases keep duplicate ordering.
func paramName(p string) string {
	name, _, _ := strings.Cut(p, "=")
	if decoded, err := url.QueryUnescape(name); err == nil {
		return decoded
	}
	return name
}

// writeSortedQuery splits raw on '&', sorts the parts by parameter name, and
// writes them to b separated by '&'. The sort is stable: repeated parameters
// keep their relative order because it is significant ("?a=1&a=2" is a=2 to
// PHP, "?a=2&a=1" is a=1; both previously shared one key, F3400). Avoids strings.Split's slice + per-part
// allocation for the common case of ≤16 params by using a stack array.
func writeSortedQuery(b *strings.Builder, raw string) {
	// Fast path: no '&' means a single param — write as-is.
	if !strings.Contains(raw, "&") {
		b.WriteString(raw)
		return
	}

	var stack [stackParamsCap]string
	parts := stack[:0]
	overflow := false

	start := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] != '&' {
			continue
		}
		if len(parts) == stackParamsCap {
			overflow = true
			break
		}
		parts = append(parts, raw[start:i])
		start = i + 1
	}
	if !overflow {
		if len(parts) == stackParamsCap {
			overflow = true
		} else {
			parts = append(parts, raw[start:])
		}
	}

	if overflow {
		// Rare: >16 params. Fall back to strings.Split + sort.Strings.
		full := strings.Split(raw, "&")
		sort.SliceStable(full, func(i, j int) bool { return paramName(full[i]) < paramName(full[j]) })
		for i, p := range full {
			if i > 0 {
				b.WriteByte('&')
			}
			b.WriteString(p)
		}
		return
	}

	// Insertion sort — O(n²) but n≤16, no allocation, branch-predictable.
	for i := 1; i < len(parts); i++ {
		v := parts[i]
		vn := paramName(v)
		j := i - 1
		for j >= 0 && paramName(parts[j]) > vn {
			parts[j+1] = parts[j]
			j--
		}
		parts[j+1] = v
	}

	for i, p := range parts {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p)
	}
}

// HashKey returns a hex-encoded FNV-1a hash of the key, used for disk
// directory sharding.
func HashKey(key string) string {
	h := fnv.New64a()
	h.Write([]byte(key))
	return formatKey(h.Sum64())
}

func formatKey(n uint64) string {
	const hex = "0123456789abcdef"
	var buf [16]byte
	for i := 15; i >= 0; i-- {
		buf[i] = hex[n&0xF]
		n >>= 4
	}
	return string(buf[:])
}

// KeyPrefix returns first 4 chars of the hash for disk cache directory sharding.
func KeyPrefix(key string) (dir1, dir2 string) {
	h := HashKey(key)
	return h[:2], h[2:4]
}
