package bandwidth

import (
	"encoding/json"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// Manager tracks bandwidth usage per domain and enforces limits.
type Manager struct {
	mu      sync.RWMutex
	limits  map[string]config.BandwidthConfig // host -> config
	usage   map[string]*DomainUsage           // host -> usage
	alertFn func(host string, limitType string, current, limit int64)

	// Request-host variants the vhost router serves for a domain (aliases,
	// implicit www./apex, wildcard suffixes) resolved to the domain's key,
	// so Record bills them against that domain.
	hosts      map[string]string
	wildcards  []wildcardKey
	configured map[string]bool // keys of all domains, with a limit or not

	saveMu sync.Mutex // taken before mu
	path   string     // state file, "" = not kept
	saved  []byte     // its content
}

type wildcardKey struct {
	suffix string // ".example.com" for "*.example.com"
	key    string
}

// DomainUsage tracks bandwidth usage for a single domain.
// Counters use atomic.Int64 to prevent race conditions on concurrent updates.
type DomainUsage struct {
	mu           sync.Mutex
	MonthlyBytes atomic.Int64 `json:"-"`
	DailyBytes   atomic.Int64 `json:"-"`
	LastReset    time.Time    `json:"last_reset"`
	DailyReset   time.Time    `json:"daily_reset"`
	LastUpdated  time.Time    `json:"last_updated"`
	Blocked      bool         `json:"blocked"`
	Throttled    bool         `json:"throttled"`
}

// Status represents the current bandwidth status for a domain.
type Status struct {
	Host         string    `json:"host"`
	MonthlyBytes int64     `json:"monthly_bytes"`
	DailyBytes   int64     `json:"daily_bytes"`
	MonthlyLimit int64     `json:"monthly_limit"`
	DailyLimit   int64     `json:"daily_limit"`
	MonthlyPct   float64   `json:"monthly_pct"`
	DailyPct     float64   `json:"daily_pct"`
	Blocked      bool      `json:"blocked"`
	Throttled    bool      `json:"throttled"`
	LastReset    time.Time `json:"last_reset"`
	DailyReset   time.Time `json:"daily_reset"`
}

// NewManager creates a new bandwidth manager.
func NewManager(domains []config.Domain) *Manager {
	m := &Manager{
		limits: make(map[string]config.BandwidthConfig),
		usage:  make(map[string]*DomainUsage),
	}
	m.UpdateDomains(domains)
	return m
}

// UpdateDomains updates the bandwidth configurations from domain list.
func (m *Manager) UpdateDomains(domains []config.Domain) {
	m.mu.Lock()
	defer m.mu.Unlock()

	newLimits := make(map[string]config.BandwidthConfig)
	hosts := make(map[string]string)
	var wildcards []wildcardKey
	// Explicit hosts first, so a derived variant (bare host of a
	// port-qualified domain, implicit www.<->apex) never takes a name another
	// domain owns explicitly — the same precedence the vhost router applies.
	var derived []string
	configured := make(map[string]bool, len(domains))
	register := func(name, key string) {
		if strings.HasPrefix(normalizeHost(name), "*.") {
			wildcards = append(wildcards, wildcardKey{suffix: normalizeHost(name)[1:], key: key})
			return
		}
		name = hostKey(name)
		if name != "" {
			hosts[name] = key
			derived = append(derived, name)
		}
	}
	for _, d := range domains {
		key := hostKey(d.Host)
		configured[key] = true
		register(d.Host, key)
		for _, alias := range d.Aliases {
			register(alias, key)
		}
		if d.Bandwidth.Enabled {
			newLimits[key] = d.Bandwidth
			// Initialize usage tracking if not exists
			if _, ok := m.usage[key]; !ok {
				m.usage[key] = &DomainUsage{
					LastReset:  time.Now(),
					DailyReset: time.Now(),
				}
			}
		}
	}
	// Derived variants, in config order, only where no domain owns the name:
	// a port-qualified host also answers on its bare host, and a portless
	// host on its www.<->apex variant.
	for _, name := range derived {
		variant := ""
		if bare := normalizeHost(name); bare != name {
			variant = bare
		} else if apex, ok := strings.CutPrefix(name, "www."); ok {
			if strings.Contains(apex, ".") {
				variant = apex
			}
		} else if strings.Contains(name, ".") {
			variant = "www." + name
		}
		if _, owned := hosts[variant]; variant != "" && !owned {
			hosts[variant] = hosts[name]
		}
	}
	sort.Slice(wildcards, func(i, j int) bool {
		return len(wildcards[i].suffix) > len(wildcards[j].suffix)
	})
	m.limits = newLimits
	m.hosts = hosts
	m.wildcards = wildcards
	m.configured = configured

	// Drop usage for domains no longer configured. Keeping it let a deleted
	// domain's counters and blocked state pass to whoever re-added the same
	// hostname (F775). Configured domains keep theirs even while bandwidth is
	// disabled, so toggling limits does not reset the month.
	for key := range m.usage {
		if !configured[key] {
			delete(m.usage, key)
		}
	}

	// Re-evaluate block/throttle state against the new limits so a raised
	// limit or a changed action takes effect immediately.
	for key, limit := range newLimits {
		usage := m.usage[key]
		usage.mu.Lock()
		evaluate(usage, limit)
		usage.mu.Unlock()
	}
}

// CarryUsage lets a site that is about to be renamed keep its counters and its
// block: the next UpdateDomains finds them under the new name and drops the old
// one. Without it a rename started the month again (F73804). undo takes it back
// when the rename does not happen.
func (m *Manager) CarryUsage(from, to string) (undo func()) {
	from, to = hostKey(from), hostKey(to)
	m.mu.Lock()
	defer m.mu.Unlock()
	usage, ok := m.usage[from]
	if !ok || from == to {
		return func() {}
	}
	prev, had := m.usage[to]
	m.usage[to] = usage
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.usage[to] != usage {
			return
		}
		if had {
			m.usage[to] = prev
		} else {
			delete(m.usage, to)
		}
	}
}

// resolveLocked maps a request host to the key of the domain that serves it.
// Caller holds m.mu.
func (m *Manager) resolveLocked(host string) string {
	// A port-qualified domain owns only its port, so try host:port first.
	if key, ok := m.hosts[hostKey(host)]; ok {
		return key
	}
	host = normalizeHost(host)
	if key, ok := m.hosts[host]; ok {
		return key
	}
	for _, w := range m.wildcards {
		if len(host) > len(w.suffix) && strings.HasSuffix(host, w.suffix) {
			return w.key
		}
	}
	return host
}

// evaluate recomputes Blocked/Throttled from the current counters and limit.
// Caller holds usage.mu.
func evaluate(usage *DomainUsage, limit config.BandwidthConfig) (blocked, throttled bool) {
	monthlyBytes := usage.MonthlyBytes.Load()
	dailyBytes := usage.DailyBytes.Load()
	monthlyLimit := int64(limit.MonthlyLimit)
	dailyLimit := int64(limit.DailyLimit)

	// Block if exceeded hard limit
	if limit.Action == "block" {
		blocked = (monthlyLimit > 0 && monthlyBytes >= monthlyLimit) ||
			(dailyLimit > 0 && dailyBytes >= dailyLimit)
	}
	// Throttle if exceeded threshold (80% for throttle, 100% for block)
	if limit.Action == "throttle" || limit.Action == "" {
		throttled = (monthlyLimit > 0 && monthlyBytes >= int64(float64(monthlyLimit)*0.8)) ||
			(dailyLimit > 0 && dailyBytes >= int64(float64(dailyLimit)*0.8))
	}
	usage.Blocked = blocked
	usage.Throttled = throttled
	return blocked, throttled
}

// Record records bandwidth usage for a domain.
// Returns true if the request should be blocked.
// normalizeHost strips any port and lowercases the host so lookups match the
// map keys, which are the configured domain hosts (normalized). The live
// dispatch path records usage with the raw request Host — which may carry a
// port (example.com:8443) or mixed case — so callers must not be relied on to
// pre-normalize.
func normalizeHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return config.CanonicalHost(host)
}

// hostKey normalizes like normalizeHost but keeps the port, so a
// port-qualified domain ("example.com:8080") keys separately from the plain
// host — the router serves them as two tenants.
func hostKey(host string) string {
	host = config.CanonicalHost(host)
	if h, p, err := net.SplitHostPort(host); err == nil && p != "" {
		return net.JoinHostPort(strings.TrimSuffix(h, "."), p)
	}
	return strings.TrimSuffix(host, ".")
}

// statusKeyLocked maps an admin/status host to its usage key: the exact
// port-qualified key when one exists, else the port-stripped host.
// Caller holds m.mu.
func (m *Manager) statusKeyLocked(host string) string {
	if k := hostKey(host); m.usage[k] != nil {
		return k
	}
	return normalizeHost(host)
}

func (m *Manager) Record(host string, bytes int64) (blocked bool, throttled bool) {
	m.mu.RLock()
	host = m.resolveLocked(host)
	limit, hasLimit := m.limits[host]
	usage, hasUsage := m.usage[host]
	alertFn := m.alertFn
	m.mu.RUnlock()

	if !hasLimit || !limit.Enabled {
		return false, false
	}

	if !hasUsage {
		return false, false
	}

	var notify func()
	usage.mu.Lock()
	defer func() {
		usage.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()

	now := time.Now()
	rollover(usage, limit, now)

	// Add bytes atomically
	usage.MonthlyBytes.Add(bytes)
	usage.DailyBytes.Add(bytes)
	usage.LastUpdated = now

	// Load current values for limit checks
	monthlyBytes := usage.MonthlyBytes.Load()
	dailyBytes := usage.DailyBytes.Load()

	// Check limits
	monthlyLimit := int64(limit.MonthlyLimit)
	dailyLimit := int64(limit.DailyLimit)

	// Send alerts when usage CROSSES a threshold this call. Comparing the
	// pre-add value to the post-add value fires exactly once per crossing
	// regardless of jump size — the old razor-thin band (pct >= 0.9 && < 0.91)
	// silently missed the alert whenever a single record jumped the ratio past
	// the band (e.g. a 100MB response against a 1GB limit).
	if alertFn != nil {
		// Call user callbacks after releasing usage.mu so they can query usage.
		notify = func() {
			crossed := func(prev, cur, lim int64, frac float64) bool {
				threshold := frac * float64(lim)
				return float64(prev) < threshold && float64(cur) >= threshold
			}
			if monthlyLimit > 0 {
				prev := monthlyBytes - bytes
				if crossed(prev, monthlyBytes, monthlyLimit, 1.0) {
					alertFn(host, "monthly_exceeded", monthlyBytes, monthlyLimit)
				} else if crossed(prev, monthlyBytes, monthlyLimit, 0.9) {
					alertFn(host, "monthly_90", monthlyBytes, monthlyLimit)
				}
			}
			if dailyLimit > 0 {
				prev := dailyBytes - bytes
				if crossed(prev, dailyBytes, dailyLimit, 1.0) {
					alertFn(host, "daily_exceeded", dailyBytes, dailyLimit)
				} else if crossed(prev, dailyBytes, dailyLimit, 0.9) {
					alertFn(host, "daily_90", dailyBytes, dailyLimit)
				}
			}
		}
	}

	return evaluate(usage, limit)
}

// rollover starts a new daily/monthly window once the current one has ended
// and re-evaluates the block against the fresh counters. Readers apply it too:
// left to Record alone, an ended window kept blocking (IsBlocked -> 503 with
// Retry-After) and showing its usage until a request was recorded (F67000).
// Caller holds usage.mu.
func rollover(usage *DomainUsage, limit config.BandwidthConfig, now time.Time) {
	reset := false
	if now.Sub(usage.LastReset) > 30*24*time.Hour {
		usage.MonthlyBytes.Store(0)
		usage.LastReset = now
		reset = true
	}
	if now.Sub(usage.DailyReset) > 24*time.Hour {
		usage.DailyBytes.Store(0)
		usage.DailyReset = now
		reset = true
	}
	if reset {
		evaluate(usage, limit)
	}
}

// SetAlertFunc sets the alert callback function.
func (m *Manager) SetAlertFunc(fn func(host string, limitType string, current, limit int64)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alertFn = fn
}

// IsBlocked returns true if the domain has exceeded its bandwidth limit.
func (m *Manager) IsBlocked(host string) bool {
	m.mu.RLock()
	host = m.statusKeyLocked(host)
	limit, hasLimit := m.limits[host]
	usage, ok := m.usage[host]
	m.mu.RUnlock()
	if !ok {
		return false
	}
	usage.mu.Lock()
	defer usage.mu.Unlock()
	if hasLimit {
		rollover(usage, limit, time.Now())
	}
	return usage.Blocked
}

// GetStatus returns the bandwidth status for a domain.
func (m *Manager) GetStatus(host string) *Status {
	m.mu.RLock()
	host = m.statusKeyLocked(host)
	limit, hasLimit := m.limits[host]
	usage, hasUsage := m.usage[host]
	m.mu.RUnlock()

	if !hasLimit || !hasUsage {
		return nil
	}

	usage.mu.Lock()
	defer usage.mu.Unlock()
	rollover(usage, limit, time.Now())

	monthlyBytes := usage.MonthlyBytes.Load()
	dailyBytes := usage.DailyBytes.Load()
	monthlyLimit := int64(limit.MonthlyLimit)
	dailyLimit := int64(limit.DailyLimit)

	status := &Status{
		Host:         host,
		MonthlyBytes: monthlyBytes,
		DailyBytes:   dailyBytes,
		MonthlyLimit: monthlyLimit,
		DailyLimit:   dailyLimit,
		Blocked:      usage.Blocked,
		Throttled:    usage.Throttled,
		LastReset:    usage.LastReset,
		DailyReset:   usage.DailyReset,
	}

	if monthlyLimit > 0 {
		status.MonthlyPct = float64(monthlyBytes) / float64(monthlyLimit) * 100
	}
	if dailyLimit > 0 {
		status.DailyPct = float64(dailyBytes) / float64(dailyLimit) * 100
	}

	return status
}

// GetAllStatus returns bandwidth status for all domains.
func (m *Manager) GetAllStatus() []Status {
	m.mu.RLock()
	hosts := make([]string, 0, len(m.limits))
	for host := range m.limits {
		hosts = append(hosts, host)
	}
	m.mu.RUnlock()
	sort.Strings(hosts) // map order would shuffle the list on every call (F73094)

	var statuses []Status
	for _, host := range hosts {
		if status := m.GetStatus(host); status != nil {
			statuses = append(statuses, *status)
		}
	}
	return statuses
}

// Reset resets the usage counters for a domain.
func (m *Manager) Reset(host string) {
	m.mu.RLock()
	host = m.statusKeyLocked(host)
	usage, ok := m.usage[host]
	m.mu.RUnlock()

	if !ok {
		return
	}

	usage.mu.Lock()
	defer usage.mu.Unlock()
	usage.MonthlyBytes.Store(0)
	usage.DailyBytes.Store(0)
	usage.LastReset = time.Now()
	usage.DailyReset = time.Now()
	usage.Blocked = false
	usage.Throttled = false
}

// Middleware returns an HTTP middleware that checks bandwidth limits.
func (m *Manager) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Resolve port, case and host variants to the configured host.
			m.mu.RLock()
			host := m.resolveLocked(r.Host)
			limit, hasLimit := m.limits[host]
			m.mu.RUnlock()

			if hasLimit {
				// Check if blocked before processing
				m.mu.RLock()
				usage := m.usage[host]
				m.mu.RUnlock()

				if usage != nil {
					usage.mu.Lock()
					rollover(usage, limit, time.Now())
					blocked := usage.Blocked
					usage.mu.Unlock()

					if blocked {
						w.WriteHeader(http.StatusServiceUnavailable)
						w.Write([]byte(`{"error":"bandwidth limit exceeded"}`))
						return
					}
				}
			}

			// Wrap response writer to capture bytes written
			rw := &responseWriter{ResponseWriter: w, host: host, manager: m}
			defer rw.recordDelta()
			next.ServeHTTP(rw, r)
		})
	}
}

// responseWriter wraps http.ResponseWriter to track bytes written.
type responseWriter struct {
	http.ResponseWriter
	host         string
	manager      *Manager
	bytesWritten int64
	recorded     int64 // bytes already reported to manager.Record
	wroteHeader  bool
}

// recordDelta reports only the bytes written since the last record. Flush and
// the post-request defer both call it; recording rw.bytesWritten directly each
// time would re-count the whole cumulative total on every flush (a streaming
// response flushed K times would bill ~K× its real size).
func (rw *responseWriter) recordDelta() {
	if delta := rw.bytesWritten - rw.recorded; delta > 0 {
		rw.manager.Record(rw.host, delta)
		rw.recorded = rw.bytesWritten
	}
}

func (rw *responseWriter) Write(p []byte) (n int, err error) {
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusOK)
	}
	n, err = rw.ResponseWriter.Write(p)
	rw.bytesWritten += int64(n)
	return
}

func (rw *responseWriter) WriteHeader(code int) {
	if rw.wroteHeader {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		rw.ResponseWriter.WriteHeader(code)
		return
	}
	rw.wroteHeader = true
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Flush() {
	// Record the bytes produced so far (delta only), then flush downstream so
	// streaming responses (SSE, chunked) actually reach the client.
	rw.recordDelta()
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Handler returns HTTP handlers for bandwidth API.
func (m *Manager) Handler() (allHandler, hostHandler http.HandlerFunc) {
	allHandler = func(w http.ResponseWriter, r *http.Request) {
		statuses := m.GetAllStatus()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(statuses)
	}
	hostHandler = func(w http.ResponseWriter, r *http.Request) {
		host := r.PathValue("host")
		status := m.GetStatus(host)
		if status == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":"domain not found or bandwidth not enabled"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(status)
	}
	return
}
