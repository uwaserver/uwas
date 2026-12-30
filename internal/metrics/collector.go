package metrics

import (
	"fmt"
	"math"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// Collector gathers Prometheus-compatible metrics.
type Collector struct {
	RequestsTotal  atomic.Int64
	RequestsByCode [6]atomic.Int64 // index 0=1xx, 1=2xx, 2=3xx, 3=4xx, 4=5xx, 5=other
	CacheHits      atomic.Int64
	CacheMisses    atomic.Int64
	CacheStales    atomic.Int64
	ActiveConns    atomic.Int64
	BytesSent      atomic.Int64
	StartTime      time.Time

	// Latency tracking: rolling window of recent request durations.
	latencyMu     sync.Mutex
	latencyBuf    []float64 // ring buffer of last N durations (seconds)
	latencyPos    int
	latencyFull   bool
	SlowThreshold time.Duration // log requests slower than this
	SlowRequests  atomic.Int64  // count of slow requests

	// Per-handler type counters
	StaticRequests   atomic.Int64
	PHPRequests      atomic.Int64
	ProxyRequests    atomic.Int64
	RedirectRequests atomic.Int64
	AppRequests      atomic.Int64

	// Per-handler latency tracking. Each known handler type owns a
	// fixed-size ring of the last handlerLatencyBufSize samples plus a
	// per-status-class counter, so the metrics page can show
	// "static p99 = 800ms" alongside the global percentiles.
	// Refs: refactor.md O4.
	handlerLatency map[string]*handlerLatencyStats

	// Per-domain bandwidth and request tracking
	domainStats sync.Map // host → *DomainStats

	// removedDomains holds the hosts RetainDomains dropped (host → struct{})
	// until a later RetainDomains lists them again. A request still in flight
	// across the removal must not re-create the entry: if the next domain
	// change re-added the hostname for another tenant, it kept that entry and
	// the new owner inherited the old one's counters (F67200).
	removedDomains sync.Map
	// portHosts holds every host configured with a port so far ("host:port"
	// → struct{}). One that was removed stays, so a request still in flight
	// is dropped as removed rather than counted for the plain host.
	portHosts sync.Map
	retainMu  sync.Mutex
	retained  map[string]bool // host set of the last RetainDomains call
}

const handlerLatencyBufSize = 2048

type handlerLatencyStats struct {
	mu       sync.Mutex
	buf      []float64
	pos      int
	full     bool
	count    atomic.Int64
	byStatus [6]atomic.Int64 // index 0=1xx, 1=2xx, 2=3xx, 3=4xx, 4=5xx, 5=other
}

func newHandlerLatencyStats() *handlerLatencyStats {
	return &handlerLatencyStats{buf: make([]float64, handlerLatencyBufSize)}
}

// DomainStats tracks per-domain bandwidth and request counts.
type DomainStats struct {
	Requests  atomic.Int64 `json:"requests"`
	BytesOut  atomic.Int64 `json:"bytes_out"`
	Status2xx atomic.Int64 `json:"status_2xx"`
	Status3xx atomic.Int64 `json:"status_3xx"`
	Status4xx atomic.Int64 `json:"status_4xx"`
	Status5xx atomic.Int64 `json:"status_5xx"`
}

const latencyBufSize = 10000 // track last 10K requests for percentile calculation

func New() *Collector {
	c := &Collector{
		StartTime:     time.Now(),
		latencyBuf:    make([]float64, latencyBufSize),
		SlowThreshold: 5 * time.Second, // default: 5s
		handlerLatency: map[string]*handlerLatencyStats{
			"static":   newHandlerLatencyStats(),
			"php":      newHandlerLatencyStats(),
			"proxy":    newHandlerLatencyStats(),
			"redirect": newHandlerLatencyStats(),
			"app":      newHandlerLatencyStats(),
		},
	}
	return c
}

func (c *Collector) RecordRequest(statusCode int) {
	c.RequestsTotal.Add(1)
	idx := statusCode/100 - 1
	if idx < 0 || idx > 4 {
		idx = 5
	}
	c.RequestsByCode[idx].Add(1)
}

// RecordLatency records the duration of a completed request.
func (c *Collector) RecordLatency(d time.Duration) {
	secs := d.Seconds()

	c.latencyMu.Lock()
	c.latencyBuf[c.latencyPos] = secs
	c.latencyPos = (c.latencyPos + 1) % latencyBufSize
	if c.latencyPos == 0 {
		c.latencyFull = true
	}
	c.latencyMu.Unlock()

	if c.SlowThreshold > 0 && d >= c.SlowThreshold {
		c.SlowRequests.Add(1)
	}
}

// Percentiles returns the p50, p95, p99, and max latencies in seconds.
func (c *Collector) Percentiles() (p50, p95, p99, max float64) {
	c.latencyMu.Lock()
	var n int
	if c.latencyFull {
		n = latencyBufSize
	} else {
		n = c.latencyPos
	}
	if n == 0 {
		c.latencyMu.Unlock()
		return
	}
	// Copy the data to avoid holding the lock during sort
	data := make([]float64, n)
	copy(data, c.latencyBuf[:n])
	c.latencyMu.Unlock()

	sort.Float64s(data)

	p50 = percentile(data, 0.50)
	p95 = percentile(data, 0.95)
	p99 = percentile(data, 0.99)
	max = data[len(data)-1]
	return
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := p * float64(len(sorted)-1)
	lower := int(math.Floor(idx))
	upper := int(math.Ceil(idx))
	if lower == upper || upper >= len(sorted) {
		return sorted[lower]
	}
	frac := idx - float64(lower)
	return sorted[lower]*(1-frac) + sorted[upper]*frac
}

// RecordHandlerLatency records the duration of a single dispatch under
// a known handler type, plus the response status class for that hit.
// Unknown handler types are dropped silently — the metrics map is
// initialized for the fixed set of dispatch outcomes Server.dispatchHandler
// knows about. Refs: refactor.md O4.
func (c *Collector) RecordHandlerLatency(handlerType string, statusCode int, d time.Duration) {
	stats, ok := c.handlerLatency[handlerType]
	if !ok {
		return
	}
	stats.count.Add(1)
	idx := statusCode/100 - 1
	if idx < 0 || idx > 4 {
		idx = 5
	}
	stats.byStatus[idx].Add(1)

	secs := d.Seconds()
	stats.mu.Lock()
	stats.buf[stats.pos] = secs
	stats.pos = (stats.pos + 1) % handlerLatencyBufSize
	if stats.pos == 0 {
		stats.full = true
	}
	stats.mu.Unlock()
}

// HandlerPercentiles returns the p50/p95/p99/max latencies for a given
// handler type, in seconds. Returns zeros if the handler type is
// unknown or has never been recorded.
func (c *Collector) HandlerPercentiles(handlerType string) (p50, p95, p99, max float64) {
	stats, ok := c.handlerLatency[handlerType]
	if !ok {
		return
	}
	stats.mu.Lock()
	n := stats.pos
	if stats.full {
		n = handlerLatencyBufSize
	}
	if n == 0 {
		stats.mu.Unlock()
		return
	}
	// Copy while holding the lock so that RecordHandlerLatency's concurrent
	// write to stats.buf[stats.pos] cannot overlap with this read. The
	// data slice is heap-allocated and independent of the ring buffer once
	// copy returns, so we can safely unlock before sorting.
	data := make([]float64, n)
	copy(data, stats.buf[:n])
	stats.mu.Unlock()

	sort.Float64s(data)
	p50 = percentile(data, 0.50)
	p95 = percentile(data, 0.95)
	p99 = percentile(data, 0.99)
	max = data[len(data)-1]
	return
}

// RecordHandlerType records which handler type served the request.
func (c *Collector) RecordHandlerType(handlerType string) {
	switch handlerType {
	case "static":
		c.StaticRequests.Add(1)
	case "php":
		c.PHPRequests.Add(1)
	case "proxy":
		c.ProxyRequests.Add(1)
	case "redirect":
		c.RedirectRequests.Add(1)
	case "app":
		c.AppRequests.Add(1)
	}
}

// maxHostLen is the longest DNS name. A longer Host is not a domain the
// router can serve, so it is not tracked.
const maxHostLen = 253

// statsHost folds the spellings the router treats as one domain (port, case,
// trailing dot) into one key, so per-domain stats neither split nor grow per
// distinct Host header.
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

// RetainDomains drops the per-domain stats of every host not in hosts, so a
// deleted domain's counters are not inherited by a re-added hostname.
func (c *Collector) RetainDomains(hosts []string) {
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
	// Mark the dropped hosts before deleting their entries (see RecordDomain).
	for h := range c.retained {
		if !keep[h] {
			c.removedDomains.Store(h, struct{}{})
		}
	}
	c.domainStats.Range(func(key, _ any) bool {
		if h, ok := key.(string); ok && !keep[h] {
			c.removedDomains.Store(h, struct{}{})
		}
		return true
	})
	for h := range keep {
		c.removedDomains.Delete(h)
	}
	c.retained = keep
	c.domainStats.Range(func(key, _ any) bool {
		if h, ok := key.(string); !ok || !keep[h] {
			c.domainStats.Delete(key)
		}
		return true
	})
}

// RecordDomain tracks per-domain request and bandwidth.
func (c *Collector) RecordDomain(host string, statusCode int, bytesOut int64) {
	host, ok := c.statsKey(host)
	if !ok {
		return
	}
	val, ok := c.domainStats.Load(host)
	if !ok {
		val, _ = c.domainStats.LoadOrStore(host, &DomainStats{})
	}
	ds := val.(*DomainStats)
	// Checked after the create: RetainDomains marks a host removed before it
	// deletes the entry, so either this sees the mark or that delete runs
	// after the create (F67200).
	if _, gone := c.removedDomains.Load(host); gone {
		c.domainStats.CompareAndDelete(host, ds)
		return
	}
	ds.Requests.Add(1)
	ds.BytesOut.Add(bytesOut)
	switch {
	case statusCode >= 200 && statusCode < 300:
		ds.Status2xx.Add(1)
	case statusCode >= 300 && statusCode < 400:
		ds.Status3xx.Add(1)
	case statusCode >= 400 && statusCode < 500:
		ds.Status4xx.Add(1)
	case statusCode >= 500 && statusCode < 600:
		ds.Status5xx.Add(1)
	}
}

// DomainStatsSnapshot returns a snapshot of all per-domain stats.
func (c *Collector) DomainStatsSnapshot() map[string]map[string]int64 {
	result := make(map[string]map[string]int64)
	c.domainStats.Range(func(key, value any) bool {
		host := key.(string)
		ds := value.(*DomainStats)
		result[host] = map[string]int64{
			"requests":   ds.Requests.Load(),
			"bytes_out":  ds.BytesOut.Load(),
			"status_2xx": ds.Status2xx.Load(),
			"status_3xx": ds.Status3xx.Load(),
			"status_4xx": ds.Status4xx.Load(),
			"status_5xx": ds.Status5xx.Load(),
		}
		return true
	})
	return result
}

func (c *Collector) RecordCache(status string) {
	switch status {
	case "HIT":
		c.CacheHits.Add(1)
	case "MISS":
		c.CacheMisses.Add(1)
	case "STALE":
		c.CacheStales.Add(1)
	}
}

// Handler returns an HTTP handler that serves Prometheus text format metrics.
func (c *Collector) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		var b strings.Builder

		fmt.Fprintf(&b, "# HELP uwas_requests_total Total HTTP requests.\n")
		fmt.Fprintf(&b, "# TYPE uwas_requests_total counter\n")
		fmt.Fprintf(&b, "uwas_requests_total %d\n", c.RequestsTotal.Load())

		fmt.Fprintf(&b, "# HELP uwas_requests_by_status HTTP requests by status code class.\n")
		fmt.Fprintf(&b, "# TYPE uwas_requests_by_status counter\n")
		codes := []string{"1xx", "2xx", "3xx", "4xx", "5xx", "other"}
		for i, label := range codes {
			fmt.Fprintf(&b, "uwas_requests_by_status{code=%q} %d\n", label, c.RequestsByCode[i].Load())
		}

		fmt.Fprintf(&b, "# HELP uwas_cache_hits_total Cache hits.\n")
		fmt.Fprintf(&b, "# TYPE uwas_cache_hits_total counter\n")
		fmt.Fprintf(&b, "uwas_cache_hits_total %d\n", c.CacheHits.Load())

		fmt.Fprintf(&b, "# HELP uwas_cache_misses_total Cache misses.\n")
		fmt.Fprintf(&b, "# TYPE uwas_cache_misses_total counter\n")
		fmt.Fprintf(&b, "uwas_cache_misses_total %d\n", c.CacheMisses.Load())

		fmt.Fprintf(&b, "# HELP uwas_cache_stales_total Stale cache entries served while revalidating.\n")
		fmt.Fprintf(&b, "# TYPE uwas_cache_stales_total counter\n")
		fmt.Fprintf(&b, "uwas_cache_stales_total %d\n", c.CacheStales.Load())

		fmt.Fprintf(&b, "# HELP uwas_connections_active Active connections.\n")
		fmt.Fprintf(&b, "# TYPE uwas_connections_active gauge\n")
		fmt.Fprintf(&b, "uwas_connections_active %d\n", c.ActiveConns.Load())

		fmt.Fprintf(&b, "# HELP uwas_bytes_sent_total Total bytes sent.\n")
		fmt.Fprintf(&b, "# TYPE uwas_bytes_sent_total counter\n")
		fmt.Fprintf(&b, "uwas_bytes_sent_total %d\n", c.BytesSent.Load())

		fmt.Fprintf(&b, "# HELP uwas_uptime_seconds Server uptime.\n")
		fmt.Fprintf(&b, "# TYPE uwas_uptime_seconds gauge\n")
		fmt.Fprintf(&b, "uwas_uptime_seconds %.0f\n", time.Since(c.StartTime).Seconds())

		// Latency percentiles
		p50, p95, p99, max := c.Percentiles()
		fmt.Fprintf(&b, "# HELP uwas_request_duration_seconds Request latency percentiles.\n")
		fmt.Fprintf(&b, "# TYPE uwas_request_duration_seconds summary\n")
		fmt.Fprintf(&b, "uwas_request_duration_seconds{quantile=\"0.5\"} %.6f\n", p50)
		fmt.Fprintf(&b, "uwas_request_duration_seconds{quantile=\"0.95\"} %.6f\n", p95)
		fmt.Fprintf(&b, "uwas_request_duration_seconds{quantile=\"0.99\"} %.6f\n", p99)
		fmt.Fprintf(&b, "uwas_request_duration_seconds{quantile=\"1.0\"} %.6f\n", max)

		fmt.Fprintf(&b, "# HELP uwas_slow_requests_total Requests exceeding slow threshold.\n")
		fmt.Fprintf(&b, "# TYPE uwas_slow_requests_total counter\n")
		fmt.Fprintf(&b, "uwas_slow_requests_total %d\n", c.SlowRequests.Load())

		fmt.Fprintf(&b, "# HELP uwas_requests_by_handler Requests by handler type.\n")
		fmt.Fprintf(&b, "# TYPE uwas_requests_by_handler counter\n")
		fmt.Fprintf(&b, "uwas_requests_by_handler{handler=\"static\"} %d\n", c.StaticRequests.Load())
		fmt.Fprintf(&b, "uwas_requests_by_handler{handler=\"php\"} %d\n", c.PHPRequests.Load())
		fmt.Fprintf(&b, "uwas_requests_by_handler{handler=\"proxy\"} %d\n", c.ProxyRequests.Load())
		fmt.Fprintf(&b, "uwas_requests_by_handler{handler=\"redirect\"} %d\n", c.RedirectRequests.Load())
		fmt.Fprintf(&b, "uwas_requests_by_handler{handler=\"app\"} %d\n", c.AppRequests.Load())

		// Per-handler latency percentiles. Refs: refactor.md O4.
		fmt.Fprintf(&b, "# HELP uwas_handler_duration_seconds Latency percentiles per handler type.\n")
		fmt.Fprintf(&b, "# TYPE uwas_handler_duration_seconds summary\n")
		for _, h := range []string{"static", "php", "proxy", "redirect", "app"} {
			hp50, hp95, hp99, hmax := c.HandlerPercentiles(h)
			fmt.Fprintf(&b, "uwas_handler_duration_seconds{handler=%q,quantile=\"0.5\"} %.6f\n", h, hp50)
			fmt.Fprintf(&b, "uwas_handler_duration_seconds{handler=%q,quantile=\"0.95\"} %.6f\n", h, hp95)
			fmt.Fprintf(&b, "uwas_handler_duration_seconds{handler=%q,quantile=\"0.99\"} %.6f\n", h, hp99)
			fmt.Fprintf(&b, "uwas_handler_duration_seconds{handler=%q,quantile=\"1.0\"} %.6f\n", h, hmax)
		}

		w.Write([]byte(b.String()))
	})
}
