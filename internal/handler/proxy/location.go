package proxy

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/router"
)

// LocationTarget returns a location's proxy_pass as the URL that request paths
// are appended to. The forms a domain upstream accepts work here as well: ws://
// and wss:// (F73392) and an address without a scheme (F73393). A trailing
// slash would double the one the path starts with (F73394).
func LocationTarget(raw string) string {
	addr := config.NormalizeProxyUpstreamAddress(raw)
	if scheme, rest, ok := strings.Cut(addr, "://"); ok {
		addr = httpScheme(strings.ToLower(scheme)) + "://" + rest
	}
	return strings.TrimRight(addr, "/")
}

// ServeLocationWebSocket tunnels a WebSocket handshake to target, the full URL
// a location's proxy_pass maps the request to. It reports false, having written
// nothing, when the backend could not be reached.
func (h *Handler) ServeLocationWebSocket(ctx *router.RequestContext, target string, insecureSkipVerify, allowPrivate bool) bool {
	u, err := url.Parse(target)
	if err != nil {
		return false
	}
	// tryWebSocket asks the backend for the request's own path.
	orig := ctx.Request
	defer func() { ctx.Request = orig }()
	ctx.Request = orig.Clone(orig.Context())
	ctx.Request.URL = u
	return h.tryWebSocket(ctx, &Backend{URL: &url.URL{Scheme: u.Scheme, Host: u.Host}},
		websocketDialOptions{insecureSkipVerify: insecureSkipVerify, allowPrivate: allowPrivate})
}

// RewriteBackendLocation points a Location header that names the backend
// itself at the client-facing scheme and host.
//
// The proxy sends the backend's own address as Host, so a backend that builds
// an absolute redirect from the Host it received (Apache mod_dir, trailing-slash
// redirects, framework redirect helpers) answers with an address the visitor
// cannot reach and that discloses the internal topology. Like nginx's default
// proxy_redirect, only a Location whose authority equals the backend's is
// rewritten; relative and third-party URLs are the backend's to choose.
// Path, query and fragment are carried over byte for byte (F40302).
func RewriteBackendLocation(h http.Header, backend *url.URL, scheme, host string) {
	loc := h.Get("Location")
	if loc == "" || backend == nil || host == "" {
		return
	}
	u, err := url.Parse(loc)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return
	}
	if !strings.EqualFold(u.Hostname(), backend.Hostname()) || effectivePort(u) != effectivePort(backend) {
		return
	}
	// u.Scheme is lower-cased by the parser, so the authority starts after the
	// first "://" of the raw value; keep everything after it untouched.
	i := strings.Index(loc, "://")
	if i < 0 {
		return
	}
	rest := loc[i+3:]
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[end:]
	} else {
		rest = ""
	}
	h.Set("Location", scheme+"://"+host+rest)
}

// effectivePort is the URL's port, or the scheme's default when it has none.
func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}
