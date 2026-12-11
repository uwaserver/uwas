package preview

import (
	"bytes"
	"strings"
)

type pair struct {
	old, new []byte
	boundary bool // old must not run on into more hostname characters
}

// Rewriter maps the site's real origin to the preview origin (responses) and
// back (requests). Only URL forms are rewritten: scheme://host, the
// JSON-escaped scheme:\/\/host, the percent-encoded scheme%3A%2F%2Fhost and
// protocol-relative //host. A bare host name in text (an e-mail address, a
// sentence) is left alone.
type Rewriter struct {
	out []pair
	in  []pair
}

// NewRewriter builds the mappings. names are the site's real hostnames
// (lowercase, no port; the domain, its www/apex twin and aliases), primary is
// the canonical one requests are sent to, realHTTPS the scheme the site is
// served on, previewHostPort the preview authority ("p-x.base" or with ":port").
func NewRewriter(names []string, primary string, realHTTPS bool, previewHostPort string) *Rewriter {
	rw := &Rewriter{}
	p := previewHostPort
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		for _, scheme := range []string{"https", "http"} {
			rw.out = append(rw.out,
				pair{[]byte(scheme + "://" + n), []byte("http://" + p), true},
				pair{[]byte(scheme + `:\/\/` + n), []byte(`http:\/\/` + p), true},
				pair{[]byte(scheme + "%3A%2F%2F" + n), []byte("http%3A%2F%2F" + p), true},
				pair{[]byte(scheme + "%3a%2f%2f" + n), []byte("http%3A%2F%2F" + p), true},
			)
		}
		rw.out = append(rw.out,
			pair{[]byte("//" + n), []byte("//" + p), true},
			pair{[]byte(`\/\/` + n), []byte(`\/\/` + p), true},
			pair{[]byte("%2F%2F" + n), []byte("%2F%2F" + p), true},
			pair{[]byte("%2f%2f" + n), []byte("%2F%2F" + p), true},
		)
	}

	scheme := "http"
	if realHTTPS {
		scheme = "https"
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
			pair{[]byte("http://" + f), []byte(scheme + "://" + primary), false},
			pair{[]byte("https://" + f), []byte(scheme + "://" + primary), false},
			pair{[]byte(`http:\/\/` + f), []byte(scheme + `:\/\/` + primary), false},
			pair{[]byte("http%3A%2F%2F" + f), []byte(scheme + "%3A%2F%2F" + primary), false},
			pair{[]byte("http%3a%2f%2f" + f), []byte(scheme + "%3A%2F%2F" + primary), false},
		)
	}
	for _, f := range forms {
		rw.in = append(rw.in, pair{[]byte(f), []byte(primary), false})
	}
	return rw
}

// ToPreview rewrites real-origin URLs in b to the preview origin.
func (rw *Rewriter) ToPreview(b []byte) []byte { return apply(b, rw.out) }

// ToReal rewrites preview-origin URLs in b back to the real origin.
func (rw *Rewriter) ToReal(b []byte) []byte { return apply(b, rw.in) }

// ToPreviewString is ToPreview for header values.
func (rw *Rewriter) ToPreviewString(s string) string { return string(rw.ToPreview([]byte(s))) }

// ToRealString is ToReal for header values and query strings.
func (rw *Rewriter) ToRealString(s string) string { return string(rw.ToReal([]byte(s))) }

func apply(b []byte, pairs []pair) []byte {
	for _, p := range pairs {
		b = replaceAll(b, p)
	}
	return b
}

func replaceAll(s []byte, p pair) []byte {
	idx := bytes.Index(s, p.old)
	if idx < 0 {
		return s
	}
	out := make([]byte, 0, len(s)+len(s)/16)
	start := 0
	for idx >= 0 {
		pos := start + idx
		end := pos + len(p.old)
		if !p.boundary || hostBoundary(s, end) {
			out = append(out, s[start:pos]...)
			out = append(out, p.new...)
		} else {
			out = append(out, s[start:end]...)
		}
		start = end
		idx = bytes.Index(s[start:], p.old)
	}
	return append(out, s[start:]...)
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
