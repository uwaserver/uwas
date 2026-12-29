// Package preview serves a site on a temporary hostname before its own domain
// points at the server (#124). An admin creates a link for a domain; requests
// for that link's hostname are answered by the domain's site as if they had
// arrived for the real name, and the real name in the response (URLs in the
// body, Location, cookies) is rewritten to the preview name so links, logins
// and redirects (WordPress siteurl/home) stay on the preview.
//
// The hostname carries a 128-bit random token, so the link itself is the
// credential; each one expires and can be revoked. Previews are served on the
// plain-HTTP listener only: there is no certificate for the preview name.
package preview

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// MaxTTL bounds how long a preview link stays valid.
const MaxTTL = 7 * 24 * time.Hour

// Entry is one preview link.
type Entry struct {
	Token     string    `json:"token"`
	Domain    string    `json:"domain"` // the configured domain's host it serves
	Host      string    `json:"host"`   // preview hostname, lowercase, no port
	Port      string    `json:"port,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
	Created   time.Time `json:"created"`
	Expires   time.Time `json:"expires"`
}

// URL is the link to open.
func (e Entry) URL() string { return "http://" + e.HostPort() + "/" }

// HostPort is the preview authority as it appears in URLs.
func (e Entry) HostPort() string {
	if e.Port == "" || e.Port == "80" {
		return e.Host
	}
	return e.Host + ":" + e.Port
}

// Status of a Lookup.
type Status int

const (
	NotPreview Status = iota
	Active
	Expired
)

// Store holds the preview links, optionally persisted as JSON.
type Store struct {
	mu      sync.RWMutex
	path    string
	entries map[string]Entry // by Host
	now     func() time.Time
}

// NewStore returns an empty in-memory store.
func NewStore() *Store {
	return &Store{entries: map[string]Entry{}, now: time.Now}
}

// SetPath sets the file the store persists to and loads it. A missing file is
// an empty store.
func (s *Store) SetPath(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []Entry
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &list); err != nil {
			return fmt.Errorf("preview store %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Switch the save destination only once its contents are known.
	s.path = path
	s.entries = map[string]Entry{}
	for _, e := range list {
		if e.Host != "" && e.Token != "" && e.Domain != "" {
			s.entries[e.Host] = e
		}
	}
	return nil
}

var tokenEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// Create adds a link for domain under base (e.g. "203-0-113-7.sslip.io"),
// valid for ttl (capped at MaxTTL).
func (s *Store) Create(domain, base, port, createdBy string, ttl time.Duration) (Entry, error) {
	if ttl <= 0 || ttl > MaxTTL {
		return Entry{}, fmt.Errorf("lifetime must be between 1 hour and %d days", int(MaxTTL/(24*time.Hour)))
	}
	base = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(base), "."))
	if base == "" {
		return Entry{}, errors.New("no preview base domain")
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Entry{}, err
	}
	token := tokenEncoding.EncodeToString(raw[:])
	now := s.now()
	e := Entry{
		Token:     token,
		Domain:    domain,
		Host:      "p-" + token + "." + base,
		Port:      port,
		CreatedBy: createdBy,
		Created:   now.UTC(),
		Expires:   now.Add(ttl).UTC(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	s.entries[e.Host] = e
	if err := s.saveLocked(); err != nil {
		delete(s.entries, e.Host)
		return Entry{}, err
	}
	return e, nil
}

// Lookup reports whether reqHost (a request's Host, any case, with or without
// port) is a preview hostname and whether it is still valid.
func (s *Store) Lookup(reqHost string) (Entry, Status) {
	if s == nil {
		return Entry{}, NotPreview
	}
	host := normalizeHost(reqHost)
	if !strings.HasPrefix(host, "p-") {
		return Entry{}, NotPreview
	}
	s.mu.RLock()
	e, ok := s.entries[host]
	s.mu.RUnlock()
	if !ok {
		return Entry{}, NotPreview
	}
	if !s.now().Before(e.Expires) {
		return e, Expired
	}
	return e, Active
}

// List returns the unexpired links, newest first.
func (s *Store) List() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pruneLocked(s.now()) {
		_ = s.saveLocked()
	}
	out := make([]Entry, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Get returns the link with token.
func (s *Store) Get(token string) (Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range s.entries {
		if e.Token == token {
			return e, true
		}
	}
	return Entry{}, false
}

// RemoveDomain deletes every link for domain (any spelling), for a domain
// that was deleted or renamed: a domain added again under the same name,
// possibly for someone else, must not inherit the old links.
func (s *Store) RemoveDomain(domain string) (int, error) {
	key := normalizeHost(domain)
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, e := range s.entries {
		if normalizeHost(e.Domain) == key {
			delete(s.entries, h)
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, s.saveLocked()
}

// RetainDomains deletes every link whose domain is not one of domains (any
// spelling): the domains a config reload left, so a domain removed from the
// config file loses its links as a panel delete does (F72200).
func (s *Store) RetainDomains(domains []string) (int, error) {
	keep := make(map[string]bool, len(domains))
	for _, d := range domains {
		keep[normalizeHost(d)] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, e := range s.entries {
		if !keep[normalizeHost(e.Domain)] {
			delete(s.entries, h)
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, s.saveLocked()
}

// Revoke deletes the link with token.
func (s *Store) Revoke(token string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for h, e := range s.entries {
		if e.Token == token {
			delete(s.entries, h)
			return true, s.saveLocked()
		}
	}
	return false, nil
}

func (s *Store) pruneLocked(now time.Time) bool {
	changed := false
	for h, e := range s.entries {
		if !now.Before(e.Expires) {
			delete(s.entries, h)
			changed = true
		}
	}
	return changed
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	list := make([]Entry, 0, len(s.entries))
	for _, e := range s.entries {
		list = append(list, e)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".previews-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

func normalizeHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.Contains(h[i:], "]") {
		h = h[:i]
	}
	return strings.TrimSuffix(h, ".")
}

// SSLIPBase returns the sslip.io name that resolves to ip ("203.0.113.7" ->
// "203-0-113-7.sslip.io", "2001:db8::1" -> "2001-db8--1.sslip.io"), or "".
func SSLIPBase(ip string) string {
	ip = strings.TrimSpace(ip)
	if ip == "" || strings.ContainsAny(ip, " /%") {
		return ""
	}
	d := strings.NewReplacer(".", "-", ":", "-").Replace(ip)
	if strings.HasPrefix(d, "-") {
		d = "0" + d
	}
	if strings.HasSuffix(d, "-") {
		d += "0"
	}
	return strings.ToLower(d) + ".sslip.io"
}
