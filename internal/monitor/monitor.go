package monitor

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

const (
	defaultInterval = 30 * time.Second
	maxChecks       = 100
	checkTimeout    = 10 * time.Second

	// maxProbeBodyBytes caps how much of the reply a probe reads. The status
	// line decides the result; the body only has to start arriving. The probed
	// site is tenant-controlled, and a "/" that is a multi-gigabyte file or an
	// endless stream used to be read for the whole checkTimeout on every sweep
	// (F49301). A reply that breaks off inside the cap is still a failed probe.
	maxProbeBodyBytes = 64 << 10

	// maxRedirects is how many hops a probe follows, as many as net/http's
	// default. Running out of hops is a failed probe: it used to hand back the
	// last 3xx as the answer, so a site stuck in a redirect loop (a bad
	// http→https rule is the usual cause) read as up while every browser
	// showed "too many redirects".
	maxRedirects = 10

	// checkConcurrency bounds how many domains are probed at once. The sweep
	// used to be a plain sequential loop, so one domain that sat out its full
	// 10s timeout delayed every domain after it — with enough sites the real
	// interval drifted far past 30s and the whole board went stale. Bounded
	// rather than unbounded so a few hundred domains cannot open a few hundred
	// sockets at once.
	checkConcurrency = 8

	// failThreshold is how many consecutive bad checks it takes to report a
	// domain as down. A single slow reply used to flip the badge immediately,
	// which is exactly what a site behind a CDN produces now and then: one
	// cold TLS handshake or one bot challenge and a healthy site reads as
	// down. Two in a row is roughly a minute of genuine trouble.
	failThreshold = 2
)

// monitorUserAgent identifies the checker while looking enough like a browser
// to get past the default bot rules on the CDNs that sit in front of these
// sites. A bare "UWAS-Monitor/1.0" was being challenged, and the 403 that came
// back was recorded as the site being unhealthy. The UWAS-Monitor token stays
// in the string: the dispatch path matches on it to keep health checks out of
// the request log, and a probe should still say what it is.
const monitorUserAgent = "Mozilla/5.0 (compatible; UWAS-Monitor/1.0; +https://github.com/uwaserver/uwas)"

// monitorURLSafetyCheck mirrors the indirection used in internal/notify so
// tests against httptest.NewServer (which always binds to 127.0.0.1) can
// disable the SSRF gate. The default policy rejects loopback, private,
// link-local, and cloud-metadata ranges.
var monitorURLSafetyCheck = config.IsWebhookURLSafe

// monitorDialControl applies the same policy to the address actually dialed,
// so a host that passes the pre-check and then re-resolves to an internal
// address (DNS rebinding) is still refused. Tests against loopback set it nil.
var monitorDialControl = config.SafeDialControl

// Monitor periodically checks domain health.
type Monitor struct {
	domainsMu sync.RWMutex
	domains   []config.Domain
	// hosts is the set of configured hosts and gen counts UpdateDomains
	// calls, both guarded by domainsMu. A check that finishes after its host
	// was removed is not stored. hostGeneration records when each current
	// host was added, so unchanged hosts can retain in-flight checks.
	hosts          map[string]struct{}
	hostGeneration map[string]uint64
	gen            uint64
	logger         *logger.Logger
	resultsMu      sync.RWMutex
	results        map[string]*HealthResult // host -> *HealthResult
	client         *http.Client
	onDown         func(host, reason string) // set before Start
}

// HealthResult holds the health status of a single domain.
type HealthResult struct {
	Host       string    `json:"host"`
	Status     string    `json:"status"` // "up", "down", "degraded"
	StatusCode int       `json:"status_code"`
	ResponseMs int64     `json:"response_ms"`
	LastCheck  time.Time `json:"last_check"`
	Uptime     float64   `json:"uptime"` // percentage over last 24h
	Checks     []Check   `json:"checks"` // last 100 checks

	// consecutiveFail counts bad checks in a row. Reported status only
	// changes once it reaches failThreshold, so a single slow or challenged
	// reply does not flip a healthy site to down.
	consecutiveFail int

	// alerted is set once onDown was called for the current outage.
	alerted bool

	// uptimeBuckets summarise every check of the last 24h in uptimeBucket
	// slices. Checks holds only the last maxChecks results (about 50
	// minutes), far less than the 24h Uptime reports on.
	uptimeBuckets []uptimeBucket
}

const (
	uptimeWindow = 24 * time.Hour
	uptimeSlot   = 10 * time.Minute
)

// uptimeBucket counts the checks that fell in one uptimeSlot.
type uptimeBucket struct {
	slot      int64
	total, up int
}

// recordUptime adds c to the 24h summary and drops slots that aged out.
func (r *HealthResult) recordUptime(c Check) {
	slot := c.Time.UnixNano() / int64(uptimeSlot)
	if n := len(r.uptimeBuckets); n > 0 && r.uptimeBuckets[n-1].slot == slot {
		r.uptimeBuckets[n-1].total++
		if c.Error == "" && c.StatusCode >= 200 && c.StatusCode < 400 {
			r.uptimeBuckets[n-1].up++
		}
	} else {
		b := uptimeBucket{slot: slot, total: 1}
		if c.Error == "" && c.StatusCode >= 200 && c.StatusCode < 400 {
			b.up = 1
		}
		r.uptimeBuckets = append(r.uptimeBuckets, b)
	}
	keep := 0
	for keep < len(r.uptimeBuckets) && !r.slotInWindow(r.uptimeBuckets[keep].slot, c.Time) {
		keep++
	}
	r.uptimeBuckets = r.uptimeBuckets[keep:]
}

func (r *HealthResult) slotInWindow(slot int64, now time.Time) bool {
	cutoff := now.Add(-uptimeWindow).UnixNano() / int64(uptimeSlot)
	return slot >= cutoff
}

// uptimePercent is the share of good checks over the last 24h as of now.
func (r *HealthResult) uptimePercent(now time.Time) float64 {
	var total, up int
	for _, b := range r.uptimeBuckets {
		if !r.slotInWindow(b.slot, now) {
			continue
		}
		total += b.total
		up += b.up
	}
	if total == 0 {
		return 100.0
	}
	return float64(up) / float64(total) * 100.0
}

// Check records a single health check result.
type Check struct {
	Time       time.Time `json:"time"`
	StatusCode int       `json:"status_code"`
	ResponseMs int64     `json:"response_ms"`
	Error      string    `json:"error,omitempty"`
}

// New creates a new Monitor for the given domains.
func New(domains []config.Domain, log *logger.Logger) *Monitor {
	// The probed site is tenant-controlled, so its redirects and its DNS are
	// too: re-apply the SSRF policy on every hop and at connect time, not
	// only to the first URL.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// The clone inherits ProxyFromEnvironment. Behind HTTP_PROXY the dial below
	// would only ever see the proxy's address, so the SSRF policy would not be
	// applied to the probed host (and a private proxy would fail every probe).
	// Probes go straight to the host.
	transport.Proxy = nil
	transport.DialContext = (&net.Dialer{
		Timeout:   checkTimeout,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			if monitorDialControl == nil {
				return nil
			}
			return monitorDialControl(network, address, c)
		},
	}).DialContext
	return &Monitor{
		domains: append([]config.Domain(nil), domains...),
		hosts:   hostSet(domains),
		logger:  log,
		results: make(map[string]*HealthResult),
		client: &http.Client{
			Timeout:   checkTimeout,
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return fmt.Errorf("stopped after %d redirects", maxRedirects)
				}
				return monitorURLSafetyCheck(req.URL.String())
			},
		},
	}
}

// SetOnDown sets the function called once per outage, when a site has failed
// failThreshold checks in a row. Call it before Start.
func (m *Monitor) SetOnDown(fn func(host, reason string)) { m.onDown = fn }

// UpdateDomains updates the domain list for health monitoring and drops the
// stored results of domains that are no longer configured, so a deleted
// domain stops being reported and a re-added one starts with a clean history.
func (m *Monitor) UpdateDomains(domains []config.Domain) {
	m.domainsMu.Lock()
	defer m.domainsMu.Unlock()
	m.domains = append([]config.Domain(nil), domains...)
	nextHosts := hostSet(domains)
	m.gen++
	if m.hostGeneration == nil {
		m.hostGeneration = make(map[string]uint64)
	}
	for host := range nextHosts {
		if _, present := m.hosts[host]; !present {
			m.hostGeneration[host] = m.gen
		}
	}
	for host := range m.hostGeneration {
		if _, present := nextHosts[host]; !present {
			delete(m.hostGeneration, host)
		}
	}
	m.hosts = nextHosts
	m.resultsMu.Lock()
	for host := range m.results {
		if _, ok := m.hosts[host]; !ok {
			delete(m.results, host)
		}
	}
	m.resultsMu.Unlock()
}

func hostSet(domains []config.Domain) map[string]struct{} {
	set := make(map[string]struct{}, len(domains))
	for _, d := range domains {
		set[d.Host] = struct{}{}
	}
	return set
}

func (m *Monitor) snapshotDomains() ([]config.Domain, uint64) {
	m.domainsMu.RLock()
	defer m.domainsMu.RUnlock()

	out := make([]config.Domain, len(m.domains))
	copy(out, m.domains)
	return out, m.gen
}

// Start launches goroutines that check each domain every 30 seconds.
// It blocks until the context is cancelled.
func (m *Monitor) Start(ctx context.Context) {
	// Run an initial check immediately for all domains.
	m.sweep(ctx)

	ticker := time.NewTicker(defaultInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.sweep(ctx)
		}
	}
}

// sweep checks every domain, up to checkConcurrency at a time, and returns
// once they have all finished. Waiting for the whole sweep keeps two rounds
// from overlapping on a host that is timing out.
func (m *Monitor) sweep(ctx context.Context) {
	domains, generation := m.snapshotDomains()
	if len(domains) == 0 {
		return
	}

	sem := make(chan struct{}, checkConcurrency)
	var wg sync.WaitGroup
	for _, d := range domains {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(d config.Domain) {
			defer wg.Done()
			defer func() { <-sem }()
			m.checkDomainGeneration(ctx, d, generation)
		}(d)
	}
	wg.Wait()
}

func (m *Monitor) checkDomain(ctx context.Context, d config.Domain) {
	m.domainsMu.RLock()
	generation := m.gen
	m.domainsMu.RUnlock()
	m.checkDomainGeneration(ctx, d, generation)
}

func (m *Monitor) checkDomainGeneration(ctx context.Context, d config.Domain, startGen uint64) {
	scheme := "http"
	if d.SSL.Mode == "auto" || d.SSL.Mode == "manual" {
		scheme = "https"
	}
	// Resolvers refuse a name that is not ASCII (F73731).
	url := scheme + "://" + config.CanonicalHost(d.Host) + "/"

	// Even though domain hosts come from operator-controlled config, refusing
	// to probe loopback / private / cloud-metadata addresses keeps a typo or
	// stale entry (e.g. Host: "169.254.169.254") from turning the monitor
	// into an internal-network scanner.
	probeErr := monitorURLSafetyCheck(url)
	if probeErr != nil {
		// A host that was already reported and now fails the check (its DNS
		// stopped resolving, or it moved into a blocked range) records a
		// failed check: skipping it left its last "up" on the board for good
		// (F66200). A host never reported stays off the board as before.
		m.resultsMu.RLock()
		_, reported := m.results[d.Host]
		m.resultsMu.RUnlock()
		if !reported {
			m.logger.Debug("monitor skipping unsafe host", "domain", d.Host, "error", probeErr)
			return
		}
	}

	// Per-check deadline bounded by both checkTimeout and the parent context
	// so a shutdown does not leave HTTP calls hanging in flight.
	reqCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	start := time.Now()
	var resp *http.Response
	err := probeErr
	if err == nil {
		req, reqErr := http.NewRequestWithContext(reqCtx, "GET", url, nil)
		if reqErr != nil {
			return
		}
		req.Header.Set("User-Agent", monitorUserAgent)
		resp, err = m.client.Do(req)
	}
	elapsed := time.Since(start).Milliseconds()

	check := Check{
		Time:       time.Now(),
		ResponseMs: elapsed,
	}

	var statusCode int
	var status string

	if err != nil {
		check.Error = err.Error()
		status = "down"
		statusCode = 0
	} else {
		_, bodyErr := io.Copy(io.Discard, io.LimitReader(resp.Body, maxProbeBodyBytes))
		resp.Body.Close()
		statusCode = resp.StatusCode
		check.StatusCode = statusCode

		if bodyErr != nil {
			check.Error = bodyErr.Error()
			status = "down"
		} else if statusCode >= 200 && statusCode < 400 {
			status = "up"
		} else if statusCode >= 400 && statusCode < 500 {
			status = "degraded"
		} else {
			status = "down"
		}
	}

	// Load or create result under lock. A check that was in flight when its
	// domain was removed must not bring the result back (lock order:
	// domainsMu, then resultsMu, as in UpdateDomains).
	m.domainsMu.RLock()
	_, configured := m.hosts[d.Host]
	if m.gen != startGen && (!configured || m.hostGeneration[d.Host] > startGen) {
		m.domainsMu.RUnlock()
		return
	}
	m.resultsMu.Lock()
	result, ok := m.results[d.Host]
	if !ok {
		result = &HealthResult{Host: d.Host}
		m.results[d.Host] = result
	}

	// Append check, keep last maxChecks
	result.Checks = append(result.Checks, check)
	if len(result.Checks) > maxChecks {
		result.Checks = result.Checks[len(result.Checks)-maxChecks:]
	}

	// A bad check has to repeat before it changes what operators see. The
	// check itself is always recorded, so uptime math still counts the blip;
	// only the headline status waits for confirmation.
	if status == "up" {
		result.consecutiveFail = 0
		result.alerted = false
		result.Status = status
	} else {
		result.consecutiveFail++
		if result.consecutiveFail >= failThreshold || result.Status == "" {
			result.Status = status
		}
	}
	result.StatusCode = statusCode
	result.ResponseMs = elapsed
	result.LastCheck = check.Time
	result.recordUptime(check)
	result.Uptime = result.uptimePercent(check.Time)
	fails := result.consecutiveFail
	// A site in maintenance answers 503 on purpose, and a check cut short by
	// the shutdown says nothing about the site.
	alert := m.onDown != nil && status == "down" && fails >= failThreshold &&
		!result.alerted && !d.Maintenance.Enabled && ctx.Err() == nil
	if alert {
		result.alerted = true
	}
	m.resultsMu.Unlock()
	m.domainsMu.RUnlock()

	if alert {
		reason := check.Error
		if reason == "" {
			reason = fmt.Sprintf("HTTP status %d", statusCode)
		}
		m.onDown(d.Host, reason)
	}

	if status != "up" {
		m.logger.Warn("domain health check",
			"domain", d.Host, "status", status, "code", statusCode,
			"response_ms", elapsed, "consecutive_failures", fails,
		)
	}
}

// calculateUptime computes uptime percentage over checks within the last 24 hours.
func calculateUptime(checks []Check) float64 {
	cutoff := time.Now().Add(-24 * time.Hour)
	var total, up int
	for _, c := range checks {
		if c.Time.Before(cutoff) {
			continue
		}
		total++
		if c.Error == "" && c.StatusCode >= 200 && c.StatusCode < 400 {
			up++
		}
	}
	if total == 0 {
		return 100.0
	}
	return float64(up) / float64(total) * 100.0
}

// Results returns all domain health results as a slice.
func (m *Monitor) Results() []HealthResult {
	var results []HealthResult

	m.resultsMu.RLock()
	defer m.resultsMu.RUnlock()

	for _, r := range m.results {
		// Return a copy to avoid races
		cp := *r
		cp.Checks = make([]Check, len(r.Checks))
		copy(cp.Checks, r.Checks)
		results = append(results, cp)
	}

	// The map has no order of its own: without this every call listed the same
	// domains differently (F49304).
	sort.Slice(results, func(i, j int) bool { return results[i].Host < results[j].Host })
	return results
}
