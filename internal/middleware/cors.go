package middleware

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/uwaserver/uwas/internal/config"
)

// CORSConfig configures CORS behavior.
type CORSConfig struct {
	AllowedOrigins   []string
	AllowedMethods   []string
	AllowedHeaders   []string
	AllowCredentials bool
	MaxAge           int // seconds
}

// CORSGuard returns a closure that applies CORS headers and handles
// the preflight response inline. Returns true when the request should
// proceed to the next handler (false on preflight termination). Refs:
// refactor.md P2/P3.
func CORSGuard(cfg CORSConfig) func(w http.ResponseWriter, r *http.Request) bool {
	if len(cfg.AllowedMethods) == 0 {
		cfg.AllowedMethods = []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"}
	}
	if len(cfg.AllowedHeaders) == 0 {
		cfg.AllowedHeaders = []string{"Content-Type", "Authorization", "X-Requested-With"}
	}
	if cfg.MaxAge == 0 {
		cfg.MaxAge = 86400
	}
	methods := strings.Join(cfg.AllowedMethods, ", ")
	headers := strings.Join(cfg.AllowedHeaders, ", ")
	isWildcard := false
	origins := make([]string, len(cfg.AllowedOrigins))
	for i, a := range cfg.AllowedOrigins {
		origins[i] = wireOrigin(a)
	}
	for _, a := range origins {
		if a == "*" {
			isWildcard = true
			break
		}
	}
	return func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		if !isOriginAllowed(origin, origins) {
			return true
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Methods", methods)
		h.Set("Access-Control-Allow-Headers", headers)
		if cfg.AllowCredentials && !isWildcard {
			h.Set("Access-Control-Allow-Credentials", "true")
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			h.Set("Access-Control-Max-Age", strconv.Itoa(cfg.MaxAge))
			w.WriteHeader(http.StatusNoContent)
			return false
		}
		return true
	}
}

// wireOrigin is a configured origin the way a browser sends it: without a
// trailing slash or the scheme's default port, and with an internationalized
// name in punycode. Written as in the address bar it never matched (F73665).
func wireOrigin(entry string) string {
	entry = strings.TrimSpace(entry)
	scheme, host, ok := strings.Cut(strings.ToLower(strings.TrimRight(entry, "/")), "://")
	if !ok {
		return entry
	}
	switch scheme {
	case "https":
		host = strings.TrimSuffix(host, ":443")
	case "http":
		host = strings.TrimSuffix(host, ":80")
	}
	return scheme + "://" + config.CanonicalHost(host)
}

func isOriginAllowed(origin string, allowed []string) bool {
	for _, a := range allowed {
		if a == "*" || strings.EqualFold(a, origin) {
			return true
		}
	}
	return false
}
