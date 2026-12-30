package analytics

import (
	"encoding/json"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/domainutil"
)

// Collector tracks per-domain analytics: page views, unique IPs,
// bandwidth, status codes, and top paths using sharded maps for concurrency.
type Collector struct {
	domains sync.Map // host → *DomainStats

	// removed holds the hosts RetainHosts dropped (host → struct{}) until a
	// later RetainHosts lists them again. A request still in flight across
	// the removal must not re-create the entry: if the next domain change
	// re-added the hostname for another tenant, it kept that entry and showed
	// them the previous owner's request (F67001).
	removed sync.Map
	// portHosts holds every host configured with a port so far ("host:port"
	// → struct{}). One that was removed stays, so a request still in flight
	// is dropped as removed rather than counted for the plain host.
	portHosts sync.Map
	// retained is the host set of the last RetainHosts call (nil before it).
	retainMu sync.Mutex
	retained map[string]bool
	// carried holds the stats of sites about to be renamed, by their new name
	// (see CarryStats). Guarded by retainMu.
	carried map[string]*DomainStats
}

// DomainStats holds analytics data for a single domain.
type DomainStats struct {
	mu          sync.Mutex
	PageViews   atomic.Int64     // hot counter: incremented on every request
	UniqueIPs   map[string]bool  `json:"unique_ips"`
	BytesSent   atomic.Int64     // hot counter: incremented on every request
	StatusCodes map[int]int64    `json:"status_codes"`
	Paths       map[string]int64 `json:"paths"`
	HourlyViews [24]int64        `json:"hourly_views"`
	Referrers   map[string]int64 `json:"referrers"`
	UserAgents  map[string]int64 `json:"user_agents"` // browser family → count

	// Rolling window: minute-level buckets for last 7 days.
	// Each bucket stores the count of views for that minute.
	minuteBuckets [minuteBucketCount]minuteBucket
	bucketPos     int
	lastBucketAt  time.Time

	// pathDrops counts new paths turned away while Paths is full; every
	// maxPaths/pathPruneEvery of them the one-hit paths are cleared out so a
	// scanner's one-off probes cannot hold the map shut against real traffic.
	pathDrops int
}

const minuteBucketCount = 7 * 24 * 60 // 7 days of minute buckets

type minuteBucket struct {
	views     int64
	bytes     int64
	timestamp time.Time
}

// New creates a new analytics Collector.
func New() *Collector {
	return &Collector{}
}

// maxHostLen is the longest DNS name. A longer Host is not a domain the
// router can serve, so it is not tracked.
const maxHostLen = 253

// maxKeyLen bounds the length of a stored path key so the per-map entry caps
// also bound memory (the request line can be up to MaxHeaderBytes).
const maxKeyLen = 2048

// pathPruneEvery sets how often a full Paths map is cleaned of one-hit paths:
// once per maxPaths/pathPruneEvery turned-away new paths.
const pathPruneEvery = 16

// statsHost folds the spellings the router treats as one domain (port, case,
// trailing dot) into one key. Each DomainStats holds a ~400 KB minute ring,
// so keying on the raw Host let every distinct spelling allocate another.
func statsHost(host string) (string, bool) {
	if len(host) > maxHostLen+len("[]:65535") {
		return "", false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	host = config.CanonicalHost(host)
	if len(host) > maxHostLen {
		return "", false
	}
	return host, true
}

// statsKey is statsHost for a site's own host: one configured with a port is a
// site of its own to the router, so it keeps the port (F73024). Any other port
// is just a spelling of the plain host.
func (c *Collector) statsKey(host string) (string, bool) {
	if k, ok := portKey(host); ok {
		if _, configured := c.portHosts.Load(k); configured {
			return k, true
		}
	}
	return statsHost(host)
}

// portKey returns the canonical "host:port", if host carries a port.
func portKey(host string) (string, bool) {
	if len(host) > maxHostLen+len("[]:65535") {
		return "", false
	}
	h, p, err := net.SplitHostPort(host)
	if err != nil || p == "" {
		return "", false
	}
	return net.JoinHostPort(config.CanonicalHost(h), p), true
}

// truncateKey shortens s to at most maxKeyLen bytes on a rune boundary.
func truncateKey(s string) string {
	if len(s) <= maxKeyLen {
		return s
	}
	i := maxKeyLen
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}

// RecordFull records a request with full context including referrer and user agent.
func (c *Collector) RecordFull(host, path, remoteAddr, referrer, userAgent string, statusCode int, bytesSent int64) {
	host, ok := c.statsKey(host)
	if !ok {
		return
	}
	path = truncateKey(path)
	stats := c.getOrCreate(host)
	// Checked after the create: RetainHosts marks a host removed before it
	// deletes the entry, so either this sees the mark or that delete runs
	// after the create (F67001).
	if _, gone := c.removed.Load(host); gone {
		c.domains.CompareAndDelete(host, stats)
		return
	}
	ip := extractIP(remoteAddr)
	now := time.Now()
	hour := now.Hour()

	// Hot counters: atomic, no lock needed.
	stats.PageViews.Add(1)
	stats.BytesSent.Add(bytesSent)

	stats.mu.Lock()
	defer stats.mu.Unlock()

	// maxDistinct caps each unbounded per-domain map so a client sending many
	// distinct IPs/referrers/user-agents can't grow them without limit (remote
	// memory exhaustion). Existing keys still update; only new keys are dropped
	// past the cap.
	const maxDistinct = 50000

	if stats.UniqueIPs == nil {
		stats.UniqueIPs = make(map[string]bool)
	}
	if stats.UniqueIPs[ip] || len(stats.UniqueIPs) < maxDistinct {
		stats.UniqueIPs[ip] = true
	}

	if stats.StatusCodes == nil {
		stats.StatusCodes = make(map[int]int64)
	}
	stats.StatusCodes[statusCode]++

	if stats.Paths == nil {
		stats.Paths = make(map[string]int64)
	}
	const maxPaths = 50000
	if _, exists := stats.Paths[path]; exists || len(stats.Paths) < maxPaths {
		stats.Paths[path]++
	} else if stats.pathDrops++; stats.pathDrops >= maxPaths/pathPruneEvery {
		// The map is full of paths. A path seen once is almost always a probe
		// (scanner, bot); drop those so a page that is new, and genuinely
		// popular, can be counted. Paths hit more than once stay, and the map
		// never exceeds maxPaths. The clean-up is rationed (one scan per
		// maxPaths/pathPruneEvery drops) so it cannot be turned into a
		// per-request O(n) scan.
		stats.pathDrops = 0
		for k, v := range stats.Paths {
			if v <= 1 {
				delete(stats.Paths, k)
			}
		}
		if len(stats.Paths) < maxPaths {
			stats.Paths[path]++
		}
	}

	stats.HourlyViews[hour]++

	// Track referrer
	if referrer != "" {
		if stats.Referrers == nil {
			stats.Referrers = make(map[string]int64)
		}
		ref, refOK := statsHost(extractRefDomain(referrer))
		// The site's own www/apex twin is not a referrer either (F72850).
		own, _ := statsHost(host) // without the port, like ref
		if refOK && ref != "" && domainutil.CanonicalDomainHostname(ref) != domainutil.CanonicalDomainHostname(own) {
			if _, ok := stats.Referrers[ref]; ok || len(stats.Referrers) < maxDistinct {
				stats.Referrers[ref]++
			}
		}
	}

	// Track user agent (browser family)
	if userAgent != "" {
		if stats.UserAgents == nil {
			stats.UserAgents = make(map[string]int64)
		}
		browser := classifyUA(userAgent)
		if _, ok := stats.UserAgents[browser]; ok || len(stats.UserAgents) < maxDistinct {
			stats.UserAgents[browser]++
		}
	}

	// Rolling minute bucket
	c.advanceBuckets(stats, now)
	idx := stats.bucketPos
	stats.minuteBuckets[idx].views++
	stats.minuteBuckets[idx].bytes += bytesSent
	stats.minuteBuckets[idx].timestamp = now
}

// advanceBuckets advances the minute bucket pointer if a new minute has started.
// Must be called with stats.mu held.
func (c *Collector) advanceBuckets(stats *DomainStats, now time.Time) {
	if stats.lastBucketAt.IsZero() {
		stats.lastBucketAt = now.Truncate(time.Minute)
		return
	}

	currentMinute := now.Truncate(time.Minute)
	if currentMinute.Equal(stats.lastBucketAt) {
		return
	}

	// Advance by the number of elapsed minutes (up to the full buffer length).
	elapsed := int(currentMinute.Sub(stats.lastBucketAt).Minutes())
	if elapsed > minuteBucketCount {
		elapsed = minuteBucketCount
	}
	for i := 0; i < elapsed; i++ {
		stats.bucketPos = (stats.bucketPos + 1) % minuteBucketCount
		stats.minuteBuckets[stats.bucketPos] = minuteBucket{}
	}
	stats.lastBucketAt = currentMinute
}

func (c *Collector) getOrCreate(host string) *DomainStats {
	if v, ok := c.domains.Load(host); ok {
		stats, ok := v.(*DomainStats)
		if ok {
			return stats
		}
	}
	stats := &DomainStats{
		UniqueIPs:   make(map[string]bool),
		StatusCodes: make(map[int]int64),
		Paths:       make(map[string]int64),
		Referrers:   make(map[string]int64),
		UserAgents:  make(map[string]int64),
	}
	actual, _ := c.domains.LoadOrStore(host, stats)
	s, ok := actual.(*DomainStats)
	if !ok {
		return stats // race-loser type mismatch: use our own
	}
	return s
}

// extractRefDomain extracts the hostname from a Referer URL.
func extractRefDomain(ref string) string {
	// Fast path: skip protocol prefix
	s := ref
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	} else {
		// A network-path reference carries the same authority without a scheme.
		s = strings.TrimPrefix(s, "//")
	}
	// Take host part (before first / or ?)
	if i := strings.IndexAny(s, "/?"); i >= 0 {
		s = s[:i]
	}
	// Strip port
	if h, _, err := net.SplitHostPort(s); err == nil {
		return h
	}
	return s
}

// classifyUA classifies a user agent string into a browser family.
func classifyUA(ua string) string {
	lower := strings.ToLower(ua)
	switch {
	case strings.Contains(lower, "googlebot"):
		return "Googlebot"
	case strings.Contains(lower, "bingbot"):
		return "Bingbot"
	case strings.Contains(lower, "bot") || strings.Contains(lower, "crawler") || strings.Contains(lower, "spider"):
		return "Bot"
	case strings.Contains(lower, "edg/") || strings.Contains(lower, "edgios") || strings.Contains(lower, "edga/"):
		return "Edge"
	case strings.Contains(lower, "fxios"):
		return "Firefox"
	case strings.Contains(lower, "crios"):
		return "Chrome"
	case strings.Contains(lower, "opr/") || strings.Contains(lower, "opera"):
		return "Opera"
	case strings.Contains(lower, "chrome") && !strings.Contains(lower, "edg/"):
		return "Chrome"
	case strings.Contains(lower, "safari") && !strings.Contains(lower, "chrome"):
		return "Safari"
	case strings.Contains(lower, "firefox"):
		return "Firefox"
	case strings.Contains(lower, "curl"):
		return "curl"
	case strings.Contains(lower, "wget"):
		return "wget"
	case strings.Contains(lower, "python"):
		return "Python"
	case strings.Contains(lower, "go-http"):
		return "Go"
	default:
		return "Other"
	}
}

// Snapshot holds a point-in-time analytics snapshot for a domain.
type Snapshot struct {
	Host          string           `json:"host"`
	PageViews     int64            `json:"page_views"`
	UniqueIPs     int              `json:"unique_ips"`
	BytesSent     int64            `json:"bytes_sent"`
	StatusCodes   map[int]int64    `json:"status_codes"`
	TopPaths      map[string]int64 `json:"top_paths"`
	HourlyViews   [24]int64        `json:"hourly_views"`
	ViewsLastHour int64            `json:"views_last_hour"`
	ViewsLast24h  int64            `json:"views_last_24h"`
	ViewsLast7d   int64            `json:"views_last_7d"`
	TopReferrers  map[string]int64 `json:"top_referrers"`
	UserAgents    map[string]int64 `json:"user_agents"`
}

// RetainHosts drops the stats of every host not in hosts (the configured
// domains). A deleted domain's paths, referrers and visitor IPs otherwise
// survived, and re-adding the hostname for another tenant showed them the
// previous owner's data.
func (c *Collector) RetainHosts(hosts []string) {
	keep := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		if k, ok := portKey(h); ok {
			c.portHosts.Store(k, struct{}{})
		}
		if k, ok := c.statsKey(h); ok {
			keep[k] = true
		}
	}
	c.retainMu.Lock()
	defer c.retainMu.Unlock()
	// Mark the dropped hosts before deleting their entries (see RecordFull).
	for h := range c.retained {
		if !keep[h] {
			c.removed.Store(h, struct{}{})
		}
	}
	c.domains.Range(func(key, _ any) bool {
		if h, ok := key.(string); ok && !keep[h] {
			c.removed.Store(h, struct{}{})
		}
		return true
	})
	for h := range keep {
		c.removed.Delete(h)
	}
	c.retained = keep
	for h, stats := range c.carried {
		if keep[h] {
			c.domains.Store(h, stats)
			delete(c.carried, h)
		}
	}
	c.domains.Range(func(key, _ any) bool {
		if h, ok := key.(string); !ok || !keep[h] {
			c.domains.Delete(key)
		}
		return true
	})
}

// CarryStats lets a site that is about to be renamed keep its statistics: the
// next RetainHosts that lists the new name puts them under it (F73841). undo is
// for a rename that does not happen.
func (c *Collector) CarryStats(from, to string) (undo func()) {
	none := func() {}
	fromKey, ok := c.statsKey(from)
	if !ok {
		return none
	}
	toKey, ok := portKey(to) // a site configured with a port keeps it
	if !ok {
		if toKey, ok = statsHost(to); !ok {
			return none
		}
	}
	v, ok := c.domains.Load(fromKey)
	if !ok || fromKey == toKey {
		return none
	}
	stats, ok := v.(*DomainStats)
	if !ok {
		return none
	}
	c.retainMu.Lock()
	defer c.retainMu.Unlock()
	if c.carried == nil {
		c.carried = make(map[string]*DomainStats)
	}
	c.carried[toKey] = stats
	return func() {
		c.retainMu.Lock()
		defer c.retainMu.Unlock()
		if c.carried[toKey] == stats {
			delete(c.carried, toKey)
		}
	}
}

// GetAll returns snapshots for all tracked domains.
func (c *Collector) GetAll() []Snapshot {
	var snapshots []Snapshot
	c.domains.Range(func(key, value any) bool {
		host, ok := key.(string)
		if !ok {
			return true
		}
		stats, ok := value.(*DomainStats)
		if !ok {
			return true
		}
		snapshots = append(snapshots, c.snapshot(host, stats))
		return true
	})
	// Range visits keys in map order; list the domains by name so the table
	// does not rearrange itself between polls (F49304).
	sort.Slice(snapshots, func(i, j int) bool { return snapshots[i].Host < snapshots[j].Host })
	return snapshots
}

// GetHost returns the analytics snapshot for a single domain.
// Returns nil if the domain has no recorded data.
func (c *Collector) GetHost(host string) *Snapshot {
	host, ok := c.statsKey(host)
	if !ok {
		return nil
	}
	v, ok := c.domains.Load(host)
	if !ok {
		return nil
	}
	stats, ok := v.(*DomainStats)
	if !ok {
		return nil
	}
	snap := c.snapshot(host, stats)
	return &snap
}

func (c *Collector) snapshot(host string, stats *DomainStats) Snapshot {
	stats.mu.Lock()
	defer stats.mu.Unlock()

	snap := Snapshot{
		Host:        host,
		PageViews:   stats.PageViews.Load(),
		UniqueIPs:   len(stats.UniqueIPs),
		BytesSent:   stats.BytesSent.Load(),
		StatusCodes: make(map[int]int64),
		TopPaths:    make(map[string]int64),
	}

	for k, v := range stats.StatusCodes {
		snap.StatusCodes[k] = v
	}

	// Top 20 paths by views
	snap.TopPaths = topN(stats.Paths, 20)

	// Top 10 referrers
	snap.TopReferrers = topN(stats.Referrers, 10)

	// User agent breakdown
	snap.UserAgents = make(map[string]int64)
	for k, v := range stats.UserAgents {
		snap.UserAgents[k] = v
	}

	// Rolling window aggregation
	now := time.Now()
	oneHourAgo := now.Add(-1 * time.Hour)
	oneDayAgo := now.Add(-24 * time.Hour)
	oneWeekAgo := now.Add(-7 * 24 * time.Hour)

	for i := 0; i < minuteBucketCount; i++ {
		b := stats.minuteBuckets[i]
		if b.timestamp.IsZero() || !b.timestamp.After(oneWeekAgo) {
			continue
		}
		snap.ViewsLast7d += b.views
		if b.timestamp.After(oneDayAgo) {
			snap.ViewsLast24h += b.views
			// HourlyViews is shown as the last 24h of traffic, so it is
			// built from the same window instead of the all-time
			// per-hour counters, which never age out.
			snap.HourlyViews[b.timestamp.Hour()] += b.views
		}
		if b.timestamp.After(oneHourAgo) {
			snap.ViewsLastHour += b.views
		}
	}

	return snap
}

// topN returns the top n entries from a map by value.
func topN(m map[string]int64, n int) map[string]int64 {
	if len(m) <= n {
		result := make(map[string]int64, len(m))
		for k, v := range m {
			result[k] = v
		}
		return result
	}

	// Find nth largest value
	type kv struct {
		key string
		val int64
	}
	entries := make([]kv, 0, len(m))
	for k, v := range m {
		entries = append(entries, kv{k, v})
	}

	// Simple selection: sort by value descending and pick top n
	for i := 0; i < n && i < len(entries); i++ {
		maxIdx := i
		for j := i + 1; j < len(entries); j++ {
			if entries[j].val > entries[maxIdx].val {
				maxIdx = j
			}
		}
		entries[i], entries[maxIdx] = entries[maxIdx], entries[i]
	}

	result := make(map[string]int64, n)
	for i := 0; i < n && i < len(entries); i++ {
		result[entries[i].key] = entries[i].val
	}
	return result
}

func extractIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

// Handler returns an HTTP handler that serves the analytics API.
// GET /api/v1/analytics - returns all domains
// GET /api/v1/analytics/{host} - returns a single domain
func (c *Collector) Handler() (allHandler, hostHandler http.HandlerFunc) {
	allHandler = func(w http.ResponseWriter, r *http.Request) {
		snapshots := c.GetAll()
		writeJSON(w, snapshots)
	}
	hostHandler = func(w http.ResponseWriter, r *http.Request) {
		host := r.PathValue("host")
		snap := c.GetHost(host)
		if snap == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":"domain not found"}` + "\n"))
			return
		}
		writeJSON(w, snap)
	}
	return
}

// writeJSON is a minimal JSON encoder to avoid importing encoding/json
// in the hot path. We import it here since this is the API response path.
func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}
