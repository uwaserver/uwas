package middleware

import (
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// Known malicious bot signatures.
// Malicious bot signatures — these are always blocked.
// Note: curl, wget, go-http-client, python-requests are NOT blocked
// because they are commonly used for legitimate monitoring, health checks,
// and API access (including UWAS's own internal requests).
var maliciousBots = []string{
	"sqlmap", "nikto", "nmap", "masscan", "zgrab",
	"dirbuster", "gobuster", "wfuzz", "ffuf",
	"nuclei", "projectdiscovery/httpx", "subfinder", // the scanner, not "python-httpx" (F73658)
	"scrapy", "ahrefsbot", "semrushbot", "dotbot",
	"mj12bot", "blexbot", "seekport",
	"censys", "shodan", "internetmeasurement",
	"thesis-research", "research-scanner",
}

// SecurityStats tracks blocked requests for the security dashboard.
type SecurityStats struct {
	WAFBlocked     atomic.Int64
	BotBlocked     atomic.Int64
	RateBlocked    atomic.Int64
	HotlinkBlocked atomic.Int64
	TotalBlocked   atomic.Int64

	// Recent blocked IPs (ring buffer)
	mu         sync.Mutex
	recentIPs  []BlockedRequest
	recentPos  int
	recentFull bool

	// observer is notified of every rejection. The autoblocker subscribes to
	// it so a source that keeps tripping the WAF, the bot guard or the rate
	// limiter graduates from "blocked per request" to "blocked at the socket",
	// without every guard needing to know the autoblocker exists.
	observer atomic.Pointer[func(ip, reason string)]
}

// SetObserver installs a callback invoked on every recorded rejection. It must
// not block: it runs inline on the request path.
func (s *SecurityStats) SetObserver(fn func(ip, reason string)) {
	if s == nil {
		return
	}
	if fn == nil {
		s.observer.Store(nil)
		return
	}
	s.observer.Store(&fn)
}

// BlockedRequest represents a single blocked request.
type BlockedRequest struct {
	Time   time.Time `json:"time"`
	IP     string    `json:"ip"`
	Path   string    `json:"path"`
	Reason string    `json:"reason"`
	UA     string    `json:"ua,omitempty"`
}

// NewSecurityStats creates a new stats tracker.
func NewSecurityStats() *SecurityStats {
	return &SecurityStats{
		recentIPs: make([]BlockedRequest, maxRecentBlocked),
	}
}

// Record adds a blocked request to stats.
func (s *SecurityStats) Record(ip, path, reason, ua string) {
	// The WAF and the bot guard pass r.RemoteAddr; every other caller passes
	// the bare IP. Store one form so the dashboard does not show "ip:port"
	// for some rejections and "ip" for the rest (F34601).
	if host, _, err := net.SplitHostPort(ip); err == nil {
		ip = host
	}
	// The path and User-Agent are attacker-supplied and a header block may be
	// up to max_header_bytes; the ring retains maxRecentBlocked of them and the
	// dashboard serves them. Bound them as the access log does (F48100).
	path = clipLogField(path, maxLogURIBytes)
	ua = clipLogField(ua, maxLogHeaderBytes)
	s.TotalBlocked.Add(1)
	switch reason {
	case "waf":
		s.WAFBlocked.Add(1)
	case "bot":
		s.BotBlocked.Add(1)
	case "rate":
		s.RateBlocked.Add(1)
	case "hotlink":
		s.HotlinkBlocked.Add(1)
	}

	s.mu.Lock()
	s.recentIPs[s.recentPos] = BlockedRequest{
		Time:   time.Now(),
		IP:     ip,
		Path:   path,
		Reason: reason,
		UA:     ua,
	}
	s.recentPos = (s.recentPos + 1) % maxRecentBlocked
	if s.recentPos == 0 {
		s.recentFull = true
	}
	s.mu.Unlock()

	if fn := s.observer.Load(); fn != nil {
		(*fn)(ip, reason)
	}
}

// Snapshot returns current stats.
func (s *SecurityStats) Snapshot() map[string]any {
	return map[string]any{
		"waf_blocked":     s.WAFBlocked.Load(),
		"bot_blocked":     s.BotBlocked.Load(),
		"rate_blocked":    s.RateBlocked.Load(),
		"hotlink_blocked": s.HotlinkBlocked.Load(),
		"total_blocked":   s.TotalBlocked.Load(),
	}
}

// RecentBlocked returns recent blocked requests.
func (s *SecurityStats) RecentBlocked() []BlockedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()

	var result []BlockedRequest
	if s.recentFull {
		for i := 0; i < maxRecentBlocked; i++ {
			idx := (s.recentPos + i) % maxRecentBlocked
			if s.recentIPs[idx].IP != "" {
				result = append(result, s.recentIPs[idx])
			}
		}
	} else {
		for i := 0; i < s.recentPos; i++ {
			result = append(result, s.recentIPs[i])
		}
	}
	// Reverse for newest-first
	for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
		result[i], result[j] = result[j], result[i]
	}
	return result
}

// isBotExemptPath reports whether a path exists specifically for automated
// clients and must be served regardless of the bot guard: robots.txt (crawl
// rules), sitemaps (URL lists for crawlers), /.well-known/ (ACME challenges,
// security.txt), and favicon.ico (fetched by everything, harmless).
func isBotExemptPath(p string) bool {
	switch {
	case p == "/robots.txt", p == "/favicon.ico":
		return true
	case strings.HasPrefix(p, "/.well-known/"):
		return true
	case strings.HasPrefix(p, "/sitemap") && !strings.Contains(p[1:], "/") &&
		(strings.HasSuffix(p, ".xml") || strings.HasSuffix(p, ".xml.gz")):
		// /sitemap.xml, /sitemap_index.xml, /sitemap.xml.gz, /sitemap1.xml (single root segment only, F72738)
		return true
	}
	return false
}

// relayedByProxy reports whether the request carries headers that only a
// reverse proxy adds.
func relayedByProxy(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "Forwarded"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

// BotGuard blocks known malicious bots and scanners.
// Localhost requests are always allowed (internal health checks, API calls);
// a request relayed through a proxy on the same host is not one (F37301).
//
// Requests without a User-Agent pass unless blockEmptyUA, if set, says
// otherwise: payment callbacks and other server-to-server calls often send none,
// and repeated refusals got their address blocked as a whole (F73780).
func BotGuard(log *logger.Logger, stats *SecurityStats, blockEmptyUA func() bool) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Skip bot check for localhost/loopback (internal requests)
			remoteIP := r.RemoteAddr
			if host, _, err := net.SplitHostPort(remoteIP); err == nil {
				remoteIP = host
			} else if remoteIP != "::1" {
				if idx := strings.LastIndex(remoteIP, ":"); idx != -1 {
					remoteIP = remoteIP[:idx]
				}
			}
			// A request relayed by a reverse proxy on this host also arrives from
			// loopback when its client address could not be resolved (the proxy
			// is not a trusted one, or its headers disagree). Forwarding
			// headers say it was relayed, so it is not a local request (F37301).
			if (remoteIP == "127.0.0.1" || remoteIP == "::1" || remoteIP == "localhost") && !relayedByProxy(r) {
				next.ServeHTTP(w, r)
				return
			}

			// Paths that exist FOR automated clients are never bot-blocked.
			// robots.txt is how a crawler learns what not to fetch — blocking a
			// bot from it is self-defeating (it cannot see the Disallow rules,
			// and a legitimate search engine, which fetches robots.txt first,
			// is locked out of the whole site). Sitemaps list URLs for
			// crawlers, and /.well-known/ carries ACME challenges and
			// security.txt that must stay reachable. These resources are public
			// and safe, so serving them even to a listed bot costs nothing.
			// The path is cleaned first: the handlers downstream resolve
			// "/.well-known/../wp-login.php" to /wp-login.php, so matching
			// the raw path let a listed scanner reach any URL by prefixing it.
			if isBotExemptPath(path.Clean(r.URL.Path)) {
				next.ServeHTTP(w, r)
				return
			}

			ua := strings.ToLower(r.Header.Get("User-Agent"))

			if ua == "" && blockEmptyUA != nil && blockEmptyUA() {
				if stats != nil {
					stats.Record(r.RemoteAddr, r.URL.Path, "bot", "")
				}
				log.Warn("blocked empty user-agent", "remote", r.RemoteAddr, "path", r.URL.Path)
				http.Error(w, "403 Forbidden", http.StatusForbidden)
				return
			}

			// Check malicious bots
			for _, bot := range maliciousBots {
				if strings.Contains(ua, bot) {
					if stats != nil {
						stats.Record(r.RemoteAddr, r.URL.Path, "bot", ua)
					}
					log.Warn("blocked malicious bot", "bot", bot, "remote", r.RemoteAddr, "path", r.URL.Path)
					http.Error(w, "403 Forbidden", http.StatusForbidden)
					return
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}
