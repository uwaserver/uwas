package router

import (
	"bufio"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// UnknownHostEntry tracks a hostname that hit the server but isn't configured.
type UnknownHostEntry struct {
	Host      string    `json:"host"`
	Hits      int64     `json:"hits"`
	FirstSeen time.Time `json:"first_seen,omitzero"` // absent: blocked, no request seen
	LastSeen  time.Time `json:"last_seen,omitzero"`
	Blocked   bool      `json:"blocked"`
}

// maxTrackedHosts caps the unknown-host map. Record is fed the raw Host header
// on the pre-auth 421 path (internal/server/server.go), so an anonymous client
// can otherwise grow the map without limit by varying one header — remote
// memory exhaustion. It also buries the feature's own signal: List sorts by
// Hits, so a flood of one-hit hosts drowns the real scanner entries.
//
// This mirrors the bounds already applied to attacker-controlled maps elsewhere
// in this codebase: analytics maxDistinct (collector.go) and the pathsafe
// target cache cap (base.go).
const maxTrackedHosts = 10000

// trackedHostsLowWater is the size an eviction sweep trims down to. Evicting in
// batches rather than one-at-a-time keeps the O(n) "find the oldest" scan
// amortised across maxTrackedHosts-lowWater inserts instead of running on every
// insert past the cap.
const trackedHostsLowWater = maxTrackedHosts - (maxTrackedHosts / 10)

// UnknownHostTracker records hostnames that don't match any configured domain.
type UnknownHostTracker struct {
	mu       sync.RWMutex
	hosts    map[string]*UnknownHostEntry
	blocked  map[string]bool // quick lookup for blocked hosts
	filePath string          // path to persist blocked hosts (empty = no persistence)
	// saveMu serializes saveBlocked from snapshot to rename, so a save that
	// snapshotted earlier can never rename over a newer one (F70400).
	saveMu sync.Mutex
}

// NewUnknownHostTracker creates a new tracker.
func NewUnknownHostTracker() *UnknownHostTracker {
	return &UnknownHostTracker{
		hosts:   make(map[string]*UnknownHostEntry),
		blocked: make(map[string]bool),
	}
}

// SetPersistPath sets the file path for saving/loading blocked hosts.
// Call this after creation and before any Block calls.
func (t *UnknownHostTracker) SetPersistPath(path string) {
	t.filePath = path
	t.loadBlocked()
}

// Record increments the hit count for an unknown host. Returns true if the host is blocked.
func (t *UnknownHostTracker) Record(host string) bool {
	host, ok := normalizeUnknownHost(host)
	if !ok {
		return false
	}

	now := time.Now()

	t.mu.Lock()
	defer t.mu.Unlock()

	if e, ok := t.hosts[host]; ok {
		e.Hits++
		e.LastSeen = now
		return e.Blocked
	}

	blocked := t.blocked[host]
	t.hosts[host] = &UnknownHostEntry{
		Host:      host,
		Hits:      1,
		FirstSeen: now,
		LastSeen:  now,
		Blocked:   blocked,
	}
	t.evictIfOver()
	return blocked
}

// evictIfOver trims the map back toward the low-water mark once it passes
// maxTrackedHosts. Caller must hold t.mu (write).
//
// Evicts the least-recently-seen entries first: those are the quietest, so a
// one-hit flood loses to a host that is still actively scanning. Blocked hosts
// are never evicted — dropping one would silently unblock it from the tracker's
// view even though t.blocked (the authoritative set, persisted separately)
// still lists it. Eviction is a memory bound, not an unblock.
func (t *UnknownHostTracker) evictIfOver() {
	if len(t.hosts) <= maxTrackedHosts {
		return
	}

	// Collect eviction candidates ordered by LastSeen ascending.
	type candidate struct {
		host     string
		lastSeen time.Time
		blocked  bool
	}
	candidates := make([]candidate, 0, len(t.hosts))
	for host, e := range t.hosts {
		candidates = append(candidates, candidate{host: host, lastSeen: e.LastSeen, blocked: e.Blocked})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].lastSeen.Before(candidates[j].lastSeen)
	})

	target := trackedHostsLowWater
	for _, c := range candidates {
		if len(t.hosts) <= target {
			break
		}
		if c.blocked {
			continue // never evict an operator-blocked host
		}
		delete(t.hosts, c.host)
	}
}

// IsBlocked returns true if the host is on the block list.
func (t *UnknownHostTracker) IsBlocked(host string) bool {
	host, ok := normalizeUnknownHost(host)
	if !ok {
		return false
	}

	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.blocked[host]
}

// Block adds a host to the block list and persists to disk.
func (t *UnknownHostTracker) Block(host string) {
	host, ok := normalizeUnknownHost(host)
	if !ok {
		return
	}

	t.mu.Lock()
	t.blocked[host] = true
	if e, ok := t.hosts[host]; ok {
		e.Blocked = true
	}
	t.mu.Unlock()
	t.saveBlocked()
}

// Unblock removes a host from the block list and persists to disk.
func (t *UnknownHostTracker) Unblock(host string) {
	host, ok := normalizeUnknownHost(host)
	if !ok {
		return
	}

	t.mu.Lock()
	delete(t.blocked, host)
	if e, ok := t.hosts[host]; ok {
		e.Blocked = false
	}
	t.mu.Unlock()
	t.saveBlocked()
}

// Dismiss removes a host from tracking entirely.
func (t *UnknownHostTracker) Dismiss(host string) {
	host, ok := normalizeUnknownHost(host)
	if !ok {
		return
	}

	t.mu.Lock()
	delete(t.hosts, host)
	delete(t.blocked, host)
	t.mu.Unlock()
	t.saveBlocked()
}

// List returns all tracked unknown hosts sorted by hit count descending. A
// blocked host is listed even when it has sent no request since the start:
// the block list outlives a restart, and one that is not shown cannot be
// lifted from the panel (F73143).
func (t *UnknownHostTracker) List() []UnknownHostEntry {
	t.mu.RLock()
	defer t.mu.RUnlock()

	entries := make([]UnknownHostEntry, 0, len(t.hosts)+len(t.blocked))
	for host, e := range t.hosts {
		if _, ok := normalizeUnknownHost(host); !ok {
			continue
		}
		entries = append(entries, *e)
	}
	for host := range t.blocked {
		if _, tracked := t.hosts[host]; !tracked {
			entries = append(entries, UnknownHostEntry{Host: host, Blocked: true})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Hits != entries[j].Hits {
			return entries[i].Hits > entries[j].Hits
		}
		return entries[i].Host < entries[j].Host
	})
	return entries
}

// BlockedHosts returns just the list of blocked hostnames.
func (t *UnknownHostTracker) BlockedHosts() []string {
	t.mu.RLock()
	defer t.mu.RUnlock()

	hosts := make([]string, 0, len(t.blocked))
	for h := range t.blocked {
		if host, ok := normalizeUnknownHost(h); ok {
			hosts = append(hosts, host)
		}
	}
	sort.Strings(hosts)
	return hosts
}

// saveBlocked writes the blocked hosts list to disk.
func (t *UnknownHostTracker) saveBlocked() {
	if t.filePath == "" {
		return
	}
	t.saveMu.Lock()
	defer t.saveMu.Unlock()
	t.mu.RLock()
	hosts := make([]string, 0, len(t.blocked))
	for h := range t.blocked {
		hosts = append(hosts, h)
	}
	t.mu.RUnlock()

	sort.Strings(hosts)
	var buf strings.Builder
	for _, h := range hosts {
		buf.WriteString(h + "\n")
	}
	// Write a temp file and rename it over the list: truncating in place left
	// a partial list on a failed write (disk full, crash), unblocking every
	// host past the cut on the next start. On any error the old file stays.
	f, err := os.CreateTemp(filepath.Dir(t.filePath), filepath.Base(t.filePath)+".tmp-*")
	if err != nil {
		return
	}
	tmp := f.Name()
	_, werr := f.WriteString(buf.String())
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil || os.Rename(tmp, t.filePath) != nil {
		os.Remove(tmp)
	}
}

// loadBlocked reads the blocked hosts list from disk.
func (t *UnknownHostTracker) loadBlocked() {
	if t.filePath == "" {
		return
	}
	f, err := os.Open(t.filePath)
	if err != nil {
		return
	}
	defer f.Close()

	t.mu.Lock()
	defer t.mu.Unlock()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		if host, ok := normalizeUnknownHost(raw); ok {
			t.blocked[host] = true
		}
	}
}

func normalizeUnknownHost(raw string) (string, bool) {
	host := strings.TrimSpace(strings.ToLower(raw))
	if host == "" {
		return "", false
	}

	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	} else if idx := strings.LastIndex(host, ":"); idx > 0 && strings.Count(host, ":") == 1 {
		host = host[:idx]
	}

	host = strings.Trim(host, "[]")
	host = strings.TrimSuffix(host, ".")
	if host == "" || host == "localhost" || host == "localhost.localdomain" {
		return "", false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", false
	}
	// Canonicalize IDN labels to punycode so Unicode and xn-- spellings share
	// the same tracking/blocklist key (F72735).
	if !asciiHost(host) {
		if canon := config.CanonicalHost(host); canon != "" {
			host = canon
		}
	}
	return host, true
}
