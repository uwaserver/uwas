package preview

import (
	"bytes"
	"strings"
	"unicode"
)

type pair struct {
	old, new []byte
	boundary bool // old must not run on into more hostname characters
	// origin: old is a real origin, so a port written after it belongs to
	// the match. Only the ports the site answers on (the scheme defaults and
	// the preview's own, e.g. a published :18080) are its origin; a URL with
	// another port is another service on that host and is left alone (F72600).
	origin bool
}

// Rewriter maps the site's real origin to the preview origin (responses) and
// back (requests). Only URL forms are rewritten: scheme://host, the
// JSON-escaped scheme:\/\/host, the percent-encoded scheme%3A%2F%2Fhost and
// protocol-relative //host, the first three also for WebSocket URLs. A bare
// host name in text (an e-mail address, a sentence) is left alone.
type Rewriter struct {
	out   []pair
	in    []pair
	ports map[string]bool // ports of the real origin (see pair.origin)
}

// NewRewriter builds the mappings. names are the site's real hostnames
// (lowercase, no port; the domain, its www/apex twin and aliases), primary is
// the canonical one requests are sent to, realHTTPS the scheme the site is
// served on, previewHostPort the preview authority ("p-x.base" or with ":port").
func NewRewriter(names []string, primary string, realHTTPS bool, previewHostPort string) *Rewriter {
	rw := &Rewriter{ports: map[string]bool{"80": true, "443": true}}
	p := previewHostPort
	if _, port, ok := strings.Cut(p, ":"); ok {
		rw.ports[port] = true
	}
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		// The preview has no certificate, so wss:// must become ws:// just as
		// https:// becomes http:// (F73144).
		for _, s := range [][2]string{{"https", "http"}, {"http", "http"}, {"wss", "ws"}, {"ws", "ws"}} {
			scheme, plain := s[0], s[1]
			rw.out = append(rw.out,
				pair{[]byte(scheme + "://" + n), []byte(plain + "://" + p), true, true},
				pair{[]byte(scheme + `:\/\/` + n), []byte(plain + `:\/\/` + p), true, true},
				pair{[]byte(scheme + "%3A%2F%2F" + n), []byte(plain + "%3A%2F%2F" + p), true, true},
				pair{[]byte(scheme + "%3a%2f%2f" + n), []byte(plain + "%3A%2F%2F" + p), true, true},
			)
		}
		rw.out = append(rw.out,
			pair{[]byte("//" + n), []byte("//" + p), true, true},
			pair{[]byte(`\/\/` + n), []byte(`\/\/` + p), true, true},
			pair{[]byte("%2F%2F" + n), []byte("%2F%2F" + p), true, true},
			pair{[]byte("%2f%2f" + n), []byte("%2F%2F" + p), true, true},
		)
	}

	scheme, wsScheme := "http", "ws"
	if realHTTPS {
		scheme, wsScheme = "https", "wss"
	}
	// The preview name is a random token, so it is matched without a
	// boundary check; the form with the port goes first.
	// With a port, its percent-encoded spelling (a redirect_to parameter)
	// must go too, or the real URL would keep the preview's port.
	forms := []string{p}
	if host, port, ok := strings.Cut(p, ":"); ok {
		forms = append(forms, host+"%3A"+port, host+"%3a"+port, host)
	}
	for _, f := range forms {
		rw.in = append(rw.in,
			pair{[]byte("http://" + f), []byte(scheme + "://" + primary), false, false},
			pair{[]byte("https://" + f), []byte(scheme + "://" + primary), false, false},
			pair{[]byte(`http:\/\/` + f), []byte(scheme + `:\/\/` + primary), false, false},
			pair{[]byte(`https:\/\/` + f), []byte(scheme + `:\/\/` + primary), false, false},
			pair{[]byte("http%3A%2F%2F" + f), []byte(scheme + "%3A%2F%2F" + primary), false, false},
			pair{[]byte("https%3A%2F%2F" + f), []byte(scheme + "%3A%2F%2F" + primary), false, false},
			pair{[]byte("http%3a%2f%2f" + f), []byte(scheme + "%3A%2F%2F" + primary), false, false},
			pair{[]byte("https%3a%2f%2f" + f), []byte(scheme + "%3A%2F%2F" + primary), false, false},
			pair{[]byte("ws://" + f), []byte(wsScheme + "://" + primary), false, false},
			pair{[]byte("wss://" + f), []byte(wsScheme + "://" + primary), false, false},
			pair{[]byte(`ws:\/\/` + f), []byte(wsScheme + `:\/\/` + primary), false, false},
			pair{[]byte(`wss:\/\/` + f), []byte(wsScheme + `:\/\/` + primary), false, false},
			pair{[]byte("ws%3A%2F%2F" + f), []byte(wsScheme + "%3A%2F%2F" + primary), false, false},
			pair{[]byte("wss%3A%2F%2F" + f), []byte(wsScheme + "%3A%2F%2F" + primary), false, false},
			pair{[]byte("ws%3a%2f%2f" + f), []byte(wsScheme + "%3A%2F%2F" + primary), false, false},
			pair{[]byte("wss%3a%2f%2f" + f), []byte(wsScheme + "%3A%2F%2F" + primary), false, false},
		)
	}
	for _, f := range forms {
		rw.in = append(rw.in, pair{[]byte(f), []byte(primary), false, false})
	}
	return rw
}

// ToPreview rewrites real-origin URLs in b to the preview origin.
func (rw *Rewriter) ToPreview(b []byte) []byte { return apply(b, rw.out, rw.ports) }

// ToReal rewrites preview-origin URLs in b back to the real origin.
func (rw *Rewriter) ToReal(b []byte) []byte { return apply(b, rw.in, nil) }

// ToPreviewString is ToPreview for header values.
func (rw *Rewriter) ToPreviewString(s string) string { return string(rw.ToPreview([]byte(s))) }

// ToRealString is ToReal for header values and query strings.
func (rw *Rewriter) ToRealString(s string) string { return string(rw.ToReal([]byte(s))) }

func apply(b []byte, pairs []pair, ports map[string]bool) []byte {
	for _, p := range pairs {
		b = replaceAll(b, p, ports)
	}
	return b
}

// index finds the first match in s. URL schemes, hostname letters and the hex
// digits of an escape are case-insensitive. Offsets stay those of the original
// bytes, so path and body text are untouched. A byte without case (":", "/",
// "%", "." ...) is searched for first: comparing at every position made a 1 MB
// page several times slower (F73853).
func (p pair) index(s []byte) int {
	k := bytes.IndexFunc(p.old, func(r rune) bool { return !unicode.IsLetter(r) })
	if k < 0 { // a single-label name
		for i := 0; i+len(p.old) <= len(s); i++ {
			if bytes.EqualFold(s[i:i+len(p.old)], p.old) {
				return i
			}
		}
		return -1
	}
	for from := k; from < len(s); from++ {
		i := bytes.IndexByte(s[from:], p.old[k])
		if i < 0 {
			return -1
		}
		from += i
		start := from - k
		if start+len(p.old) > len(s) {
			return -1
		}
		if bytes.EqualFold(s[start:start+len(p.old)], p.old) {
			return start
		}
	}
	return -1
}

func replaceAll(s []byte, p pair, ports map[string]bool) []byte {
	idx := p.index(s)
	if idx < 0 {
		return s
	}
	out := make([]byte, 0, len(s)+len(s)/16)
	start := 0
	for idx >= 0 {
		pos := start + idx
		end := pos + len(p.old)
		match := !p.boundary || hostBoundary(s, end)
		if match && p.origin {
			if n, port := portAfter(s, end); n > 0 {
				match = ports[port]
				if match {
					end += n
				}
			}
		}
		if match {
			out = append(out, s[start:pos]...)
			out = append(out, p.new...)
		} else {
			out = append(out, s[start:end]...)
		}
		start = end
		idx = p.index(s[start:])
	}
	return append(out, s[start:]...)
}

// portAfter returns the length of a port written at s[i] (":8080", or
// "%3A8080" in a percent-encoded URL) and the port, or 0 when none is.
func portAfter(s []byte, i int) (int, string) {
	sep := 0
	switch {
	case i < len(s) && s[i] == ':':
		sep = 1
	case bytes.HasPrefix(s[i:], []byte("%3A")) || bytes.HasPrefix(s[i:], []byte("%3a")):
		sep = 3
	default:
		return 0, ""
	}
	j := i + sep
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if j == i+sep {
		return 0, ""
	}
	return j - i, string(s[i+sep : j])
}

// hostBoundary reports whether the hostname that ended at s[i] really ends
// there: "https://example.com/x" yes, "https://example.com.au" or
// "https://example.company" no. A dot followed by a non-host byte (the end of
// a sentence) is a boundary.
func hostBoundary(s []byte, i int) bool {
	if i >= len(s) {
		return true
	}
	c := s[i]
	if isHostByte(c) {
		return false
	}
	if c == '.' {
		return i+1 >= len(s) || !isHostByte(s[i+1])
	}
	return true
}

func isHostByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

// fixSetCookie makes a cookie the site sets usable on the preview host: the
// Domain attribute names the real host (the browser would reject it), Secure
// cannot be stored over plain HTTP, and SameSite=None requires Secure.
func fixSetCookie(v string) string {
	parts := strings.Split(v, ";")
	out := parts[:1]
	for _, a := range parts[1:] {
		key, val, _ := strings.Cut(strings.TrimSpace(a), "=")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "domain", "secure", "partitioned":
			continue
		case "samesite":
			if strings.EqualFold(strings.TrimSpace(val), "none") {
				continue
			}
		}
		out = append(out, a)
	}
	return strings.Join(out, ";")
}

// fixCSP drops directives that would push the plain-HTTP preview to HTTPS.
func fixCSP(v string, rw *Rewriter) string {
	parts := strings.Split(rw.ToPreviewString(v), ";")
	out := parts[:0]
	for _, d := range parts {
		name := strings.ToLower(strings.TrimSpace(d))
		if name == "upgrade-insecure-requests" || name == "block-all-mixed-content" {
			continue
		}
		out = append(out, d)
	}
	return strings.Join(out, ";")
}
