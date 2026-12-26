package admin

import (
	"slices"
	"strings"

	"github.com/uwaserver/uwas/internal/config"
)

// assignPHPToNewSite gives a PHP site that was registered outside the domain
// form (clone, bulk import, cPanel import) its PHP, as adding a domain does.
// Imported sites had no address and answered 502 until a restart; a clone ran in
// the worker of its source, named by sourceHost, whose settings it copied
// (F72999). The site must be in the configuration already and is saved by the
// caller afterwards, so that the file names the new address too.
func (s *Server) assignPHPToNewSite(host, sourceHost string) {
	mgr := s.phpMgr
	if mgr == nil {
		return
	}
	s.configMu.RLock()
	i := slices.IndexFunc(s.config.Domains, func(d config.Domain) bool { return d.Host == host })
	if i < 0 || s.config.Domains[i].Type != "php" {
		s.configMu.RUnlock()
		return
	}
	d := s.config.Domains[i]
	s.configMu.RUnlock()

	version := ""
	if sourceHost != "" {
		for _, dp := range mgr.GetDomainInstances() {
			if dp.Domain != sourceHost {
				continue
			}
			version = dp.Version
			if !dp.Dedicated && d.PHP.Pool != config.PHPPoolDedicated && dp.ListenAddr != "" {
				// The system php-fpm or a pool UWAS does not run: any number
				// of sites use the same address.
				mgr.RegisterExistingDomain(host, dp.Version, dp.ListenAddr, d.Root, d.PHP.ConfigOverrides)
				s.setSitePHP(host, dp.ListenAddr, d.PHP.Version)
				return
			}
		}
	}
	status := mgr.Status()
	if len(status) == 0 {
		_ = mgr.Detect()
		status = mgr.Status()
	}
	for _, st := range status {
		if version == "" && !st.Disabled && st.Running && strings.Contains(st.SAPI, "fpm") {
			version = st.Version
		}
	}
	for _, st := range status {
		if version == "" && !st.Disabled {
			version = st.Version
		}
	}
	mgr.SetDomainPool(host, d.PHP.Pool == config.PHPPoolDedicated)
	inst, err := mgr.AssignDomainWithRoot(host, version, d.Root)
	if err != nil {
		s.logger.Warn("no PHP assigned to the new site", "domain", host, "error", err)
		if sourceHost != "" {
			s.setSitePHP(host, "", d.PHP.Version) // never the source's worker
		}
		return
	}
	for key, value := range d.PHP.ConfigOverrides {
		if err := mgr.SetDomainConfig(host, key, value); err != nil {
			s.logger.Warn("php.ini override not applied to the new site", "domain", host, "key", key, "error", err)
		}
	}
	s.setSitePHP(host, inst.ListenAddr, version)
	if err := mgr.StartDomain(host); err != nil {
		s.logger.Warn("PHP auto-start failed", "domain", host, "error", err)
	}
}

func (s *Server) setSitePHP(host, addr, version string) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	for i := range s.config.Domains {
		if s.config.Domains[i].Host == host {
			s.config.Domains[i].PHP.FPMAddress = addr
			s.config.Domains[i].PHP.Version = version
			return
		}
	}
}

// dropUnsavedSites takes back new sites whose configuration could not be
// written. Left in memory they were not served, a retry skipped them as already
// configured, and the next unrelated save made them permanent (F73003).
func (s *Server) dropUnsavedSites(hosts []string) {
	s.configMu.Lock()
	s.config.Domains = slices.DeleteFunc(slices.Clone(s.config.Domains), func(d config.Domain) bool {
		return slices.Contains(hosts, d.Host)
	})
	s.configMu.Unlock()
	for _, host := range hosts {
		if s.phpMgr != nil {
			s.phpMgr.UnassignDomain(host)
			s.phpMgr.SetDomainPool(host, false)
		}
		s.removeDomainFile(host) // the write may have failed after this one
	}
}
