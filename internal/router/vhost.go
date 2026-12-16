package router

import (
	"sort"
	"strings"
	"sync/atomic"

	"github.com/uwaserver/uwas/internal/config"
)

// vhostMap holds the read-mostly routing data. Swapped atomically on reload.
type vhostMap struct {
	exact     map[string]*config.Domain // exact host → domain
	wildcards []wildcardEntry           // sorted by length desc (longest match first)
	fallback  *config.Domain            // default if nothing matches
}

// VHostRouter routes incoming requests to domain configurations based on Host header.
type VHostRouter struct {
	// current is swapped atomically on reload — readers see either old or new, never partial.
	current atomic.Pointer[vhostMap]
}

type wildcardEntry struct {
	suffix string // e.g. ".example.com" for "*.example.com"
	port   string // e.g. ":8443" for "*.example.com:8443"; "" when unported
	domain *config.Domain
}

// newWildcardEntry splits a port-qualified wildcard ("*.example.com:8443")
// into suffix and port: LookupWithStatus matches the suffix against the host
// with its port already stripped, so a suffix carrying the port never matched
// (F70401).
func newWildcardEntry(host string, d *config.Domain) wildcardEntry {
	suffix, port := host[1:], "" // "*.example.com" → ".example.com"
	if idx := strings.LastIndex(suffix, ":"); idx != -1 {
		suffix, port = suffix[:idx], suffix[idx:]
	}
	return wildcardEntry{suffix: suffix, port: port, domain: d}
}

func NewVHostRouter(domains []config.Domain) *VHostRouter {
	r := &VHostRouter{}
	r.store(domains)
	return r
}

// store builds a new vhostMap and atomically swaps it.
func (r *VHostRouter) store(domains []config.Domain) {
	exact := make(map[string]*config.Domain, len(domains)*2)
	var derived derivedHosts
	var wildcards []wildcardEntry
	var fallback *config.Domain

	for i := range domains {
		d := &domains[i]
		host := normalizeConfiguredHost(d.Host)

		if strings.HasPrefix(host, "*.") {
			wildcards = append(wildcards, newWildcardEntry(host, d))
		} else {
			registerExactHost(exact, &derived, host, d)
		}

		// Register aliases
		for _, alias := range d.Aliases {
			alias = normalizeConfiguredHost(alias)
			if strings.HasPrefix(alias, "*.") {
				wildcards = append(wildcards, newWildcardEntry(alias, d))
			} else {
				registerExactHost(exact, &derived, alias, d)
			}
		}

		// First domain is fallback
		if fallback == nil {
			fallback = d
		}
	}

	// Derived keys fill only what no domain claims explicitly. www/apex
	// variants go before the bare key of a port-qualified host: that domain
	// explicitly owns just its port, so it must not take the unported name from
	// a domain whose www/apex variant it is (order-dependent otherwise).
	derived.fill(exact)

	// Sort wildcards by suffix length descending (longest match first); for
	// equal lengths a port-qualified entry goes first, so it wins on its own
	// port over an unported wildcard for the same suffix. Stable, so among
	// port-qualified wildcards for one suffix the first configured supplies
	// the derived match, as derivedHosts.fill does for exact hosts.
	sort.SliceStable(wildcards, func(i, j int) bool {
		if len(wildcards[i].suffix) != len(wildcards[j].suffix) {
			return len(wildcards[i].suffix) > len(wildcards[j].suffix)
		}
		return wildcards[i].port != "" && wildcards[j].port == ""
	})

	m := &vhostMap{
		exact:     exact,
		wildcards: wildcards,
		fallback:  fallback,
	}
	r.current.Store(m)
}

// normalizeConfiguredHost lowercases a configured host or alias and trims
// whitespace and the absolute-form dot, so "*.example.com." registers the
// same wildcard suffix that LookupWithStatus matches (it trims the request's
// dot too).
func normalizeConfiguredHost(host string) string {
	return config.CanonicalHost(host)
}

// derivedHosts collects the keys a host implies but does not name, in the
// order they may claim an unregistered key.
type derivedHosts struct {
	variants []derivedHost // www.X <-> X of an unported host
	portBare []derivedHost // X of a port-qualified host X:port
}

type derivedHost struct {
	key    string
	domain *config.Domain
}

func (h *derivedHosts) fill(exact map[string]*config.Domain) {
	for _, list := range [][]derivedHost{h.variants, h.portBare} {
		for _, e := range list {
			if _, exists := exact[e.key]; !exists {
				exact[e.key] = e.domain
			}
		}
	}
}

func registerExactHost(exact map[string]*config.Domain, derived *derivedHosts, host string, d *config.Domain) {
	host = config.CanonicalHost(host)
	if host == "" {
		return
	}
	exact[host] = d
	if idx := strings.LastIndex(host, ":"); idx != -1 {
		// The bare host is derived, so it must not clobber another domain's
		// explicit registration of it (Lookup strips the port before matching).
		derived.portBare = append(derived.portBare, derivedHost{host[:idx], d})
		return
	}
	// Implicit www.↔apex variants: only fill them when no domain explicitly
	// owns the key. An implicit/derived registration must never clobber
	// another domain's explicit host — otherwise registering www.example.com
	// would hijack a different tenant's explicit example.com (last-writer-wins,
	// order-dependent).
	if strings.HasPrefix(host, "www.") {
		apex := strings.TrimPrefix(host, "www.")
		if apex != "" && strings.Contains(apex, ".") {
			derived.variants = append(derived.variants, derivedHost{apex, d})
		}
		return
	}
	if !strings.HasPrefix(host, "*.") && strings.Contains(host, ".") {
		derived.variants = append(derived.variants, derivedHost{"www." + host, d})
	}
}

// Lookup finds the domain config for a given host. Wrapper over
// LookupWithStatus for callers that don't need the configured-vs-fallback
// signal.
func (r *VHostRouter) Lookup(host string) *config.Domain {
	d, _ := r.LookupWithStatus(host)
	return d
}

// LookupWithStatus finds the domain config and reports whether the match was
// against a real configured host/wildcard (true) versus the default fallback
// (false). One pass over the map + wildcard list instead of two — used by the
// HTTP entry path which needed both pieces of information per request
// (was P10).
func (r *VHostRouter) LookupWithStatus(host string) (*config.Domain, bool) {
	host = strings.ToLower(host)
	port := ""
	if idx := strings.LastIndex(host, ":"); idx != -1 {
		host, port = host[:idx], host[idx:]
	}
	// Registration trims the absolute-form dot; match it here too.
	host = strings.TrimSuffix(host, ".")
	// A Unicode Host header ("bücher.example") is the same site as its
	// punycode form, which is how registration keys it (F12600).
	if !asciiHost(host) {
		host = config.CanonicalHost(host)
	}

	m := r.current.Load()

	// A port-qualified host ("example.com:8080") owns only that port.
	if port != "" {
		if d, ok := m.exact[host+port]; ok {
			return d, true
		}
	}
	if d, ok := m.exact[host]; ok {
		return d, true
	}
	// A port-qualified wildcard owns its port; on any other port (or a
	// portless SNI lookup) it is only a derived match, the way an exact
	// "example.com:8080" also fills the bare "example.com" key: it yields to
	// an unported wildcard that matches.
	var derived *config.Domain
	for _, wc := range m.wildcards {
		// Require at least one non-empty subdomain label before ".suffix" (F72734).
		if len(host) <= len(wc.suffix) || !strings.HasSuffix(host, wc.suffix) {
			continue
		}
		if wc.port == "" || wc.port == port {
			return wc.domain, true
		}
		if derived == nil {
			derived = wc.domain
		}
	}
	if derived != nil {
		return derived, true
	}
	return m.fallback, false
}

// IsConfigured returns true if the host matches a configured domain (exact or
// wildcard), as opposed to falling through to the default fallback. Thin
// wrapper over LookupWithStatus; kept for back-compat with existing callers.
func (r *VHostRouter) IsConfigured(host string) bool {
	_, ok := r.LookupWithStatus(host)
	return ok
}

// Update replaces all domain configurations (hot reload).
func (r *VHostRouter) Update(domains []config.Domain) {
	r.store(domains)
}

func asciiHost(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
