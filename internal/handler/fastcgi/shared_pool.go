package fastcgi

import (
	"path/filepath"
	"strings"

	"github.com/uwaserver/uwas/internal/config"
)

// SetDomains records which PHP domains share a FastCGI address, so php.max_upload
// is sent only where it cannot reach another site.
//
// A php-fpm worker keeps a PHP_ADMIN_VALUE one request sets for every later
// request it serves, whatever site that request is for (checked with PHP 8.3
// php-fpm), and php-fpm offers no way to reset it. On an address several
// domains share, one domain's max_upload therefore became every other
// domain's upload limit, admin-locked so their .user.ini could no longer
// change it. Nor can UWAS send a reset value for the others: the pool's own
// limit may come from php.ini or from the pool config, which UWAS cannot read
// reliably. So the limits are sent only on an address no other PHP domain
// uses, or one whose domains all ask for the same limit. Elsewhere the pool's
// own limit applies (a dedicated pool, #127, gives a domain its own).
//
// Called at startup and on every domain change or reload. Until it is first
// called every address counts as unshared, as before.
func (h *Handler) SetDomains(domains []config.Domain) {
	limits := make(map[string]config.ByteSize)
	conflict := make(map[string]bool)
	for _, d := range domains {
		if d.Type != "php" || d.PHP.FPMAddress == "" {
			continue
		}
		addr := normalizeFPMAddr(d.PHP.FPMAddress)
		if prev, seen := limits[addr]; seen && prev != d.PHP.MaxUpload {
			conflict[addr] = true
		}
		limits[addr] = d.PHP.MaxUpload
	}
	sendable := make(map[string]bool, len(limits))
	for addr := range limits {
		sendable[addr] = !conflict[addr]
	}
	h.uploadAddrs.Store(&sendable)
	// A domain warned about once is warned about again if a later change
	// puts it back on a shared address.
	h.uploadWarned.Clear()
	h.tmpWarned.Clear()
	h.normAddrs.Clear()
}

// uploadLimitFor returns the max_upload to send for domain on addr: its own,
// or 0 when addr is shared with domains asking for a different limit or is
// not a configured domain's address.
func (h *Handler) uploadLimitFor(domain *config.Domain, addr string) config.ByteSize {
	if domain.PHP.MaxUpload <= 0 {
		return domain.PHP.MaxUpload
	}
	p := h.uploadAddrs.Load()
	if p == nil {
		return domain.PHP.MaxUpload
	}
	norm, ok := h.normAddrs.Load(addr)
	if !ok {
		// Resolving a socket symlink is a syscall; do it once per address.
		norm, _ = h.normAddrs.LoadOrStore(addr, normalizeFPMAddr(addr))
	}
	sendable, known := (*p)[norm.(string)]
	if sendable {
		return domain.PHP.MaxUpload
	}
	if _, warned := h.uploadWarned.LoadOrStore(domain.Host, true); !warned && h.logger != nil {
		reason := "the domain's PHP address is shared with domains asking for a different limit, and php-fpm would keep this one for their requests"
		if !known {
			reason = "the domain's PHP address is not in the configuration, so whether other sites share it is unknown"
		}
		h.logger.Warn("php.max_upload not applied: "+reason+"; use a dedicated pool (php.pool: dedicated)",
			"domain", domain.Host, "address", addr)
	}
	return 0
}

// normalizeFPMAddr gives the spellings of one FastCGI address a single form:
// "unix:/run/php/x.sock", "/run/php/x.sock" and a symlink to it are one
// address, as are "tcp:php:9000", "tcp://php:9000" and "php:9000".
func normalizeFPMAddr(addr string) string {
	a := strings.TrimSpace(addr)
	switch {
	case strings.HasPrefix(a, "unix://"):
		a = a[len("unix://"):]
	case strings.HasPrefix(a, "unix:"):
		a = a[len("unix:"):]
	case strings.HasPrefix(a, "tcp://"):
		return "tcp:" + strings.ToLower(a[len("tcp://"):])
	case strings.HasPrefix(a, "tcp:"):
		return "tcp:" + strings.ToLower(a[len("tcp:"):])
	case !strings.HasPrefix(a, "/"):
		return "tcp:" + strings.ToLower(a)
	}
	p := filepath.Clean(a)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return "unix:" + p
}
