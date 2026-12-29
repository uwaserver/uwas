package server

import (
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// phpAssignments is the part of the PHP manager keepAssignedPHPAddrs reads.
type phpAssignments interface {
	GetDomainInstances() []phpmanager.DomainPHP
}

// keepAssignedPHPAddrs carries the PHP addresses UWAS assigned at runtime into
// a config just read from disk.
//
// A reload replaces the live config with the file's, and a PHP domain's
// php.fpm_address in the file is whatever it said there: often nothing, which
// loads as the default socket. The address UWAS assigned at startup (a worker
// of its own, or the system php-fpm socket it found) lived only in memory, so
// after a reload the domain's requests went to an address nothing listens on
// and every PHP page answered 502, until a restart assigned it again.
//
// A domain on a worker UWAS started (a dedicated pool or a per-domain
// php-cgi) keeps that worker's address: the file cannot name it, and a
// reachable default socket in the file would otherwise move a dedicated
// domain onto the shared pool without a word. A domain on a shared address
// keeps it only when the file's address cannot be reached, so an fpm_address
// pointed at a pool that is up takes effect as before.
func keepAssignedPHPAddrs(mgr phpAssignments, domains []config.Domain, reachable func(string) bool) {
	if mgr == nil {
		return
	}
	assigned := make(map[string]phpmanager.DomainPHP)
	for _, dp := range mgr.GetDomainInstances() {
		if dp.ListenAddr != "" {
			assigned[dp.Domain] = dp
		}
	}
	for i := range domains {
		d := &domains[i]
		if d.Type != "php" {
			continue
		}
		dp, ok := assigned[d.Host]
		if !ok || d.PHP.FPMAddress == dp.ListenAddr {
			continue
		}
		// The default socket can be another version's than the site's (F72943).
		other, _ := mgr.(interface {
			SocketOfOtherVersion(addr, version string) bool
		})
		if dp.Dedicated || d.PHP.FPMAddress == "" || other != nil && isOtherPHPVersion(other, d.PHP) || !reachable(d.PHP.FPMAddress) {
			d.PHP.FPMAddress = dp.ListenAddr
		}
	}
}
