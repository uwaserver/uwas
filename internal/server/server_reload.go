package server

import (
	"fmt"
	"slices"
	"sync"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/mcp"
	"github.com/uwaserver/uwas/internal/middleware"
)

// reload re-reads and applies the config file.
func (s *Server) reload() error {
	if s.configPath == "" {
		return fmt.Errorf("no config path set")
	}

	// One domain list is applied at a time (F72929); released before the apps
	// refresh, which can take long.
	s.domainApplyMu.Lock()
	applied := sync.OnceFunc(s.domainApplyMu.Unlock)
	defer applied()

	// Load, apply and publish under the config write lock shared with the
	// admin API (and after any in-flight persist). Loading outside it let an
	// admin write land between config.Load and the overwrite below: the API
	// answered 201 and the reload then wiped the change from the live config
	// (F691). The apps refresh at the end stays outside the lock.
	if s.persistLock != nil {
		s.persistLock.Lock()
	}
	mu := s.cfgMu()
	mu.Lock()
	unlock := func() {
		mu.Unlock()
		if s.persistLock != nil {
			s.persistLock.Unlock()
		}
	}

	newCfg, err := config.Load(s.configPath)
	if err != nil {
		unlock()
		return fmt.Errorf("reload config: %w", err)
	}
	logConfigWarnings(s.logger, newCfg)
	// PHP addresses assigned at runtime are not in the file; without them a
	// domain on a worker UWAS started answered 502 after every reload.
	if s.phpMgr != nil {
		keepAssignedPHPAddrs(s.phpMgr, newCfg.Domains, isAddrReachable)
	}

	// The admin API refuses to bind on a public address without credentials or
	// behind a placeholder key, but it binds once and the key changes under it
	// on a reload (and the legacy single key is read live): a file that names
	// such a key would leave the bound API open or guessable at once. Refuse
	// it when the running credentials were acceptable. If they already were
	// not, the listener never came up (or was already exposed) and this
	// reload may be the one that fixes it (F16200).
	if s.adminListen != "" {
		cur := s.config.Global
		if config.AdminExposureError(s.adminListen, cur.Admin.APIKey, cur.Users.Enabled) == nil {
			if xerr := config.AdminExposureError(s.adminListen, newCfg.Global.Admin.APIKey, newCfg.Global.Users.Enabled); xerr != nil {
				unlock()
				return fmt.Errorf("reload refused: %w", xerr)
			}
		}
	}

	// global.log_level was read once at startup and never again: a reload
	// accepted a new value, wrote it to the config and showed it in the panel
	// while the process kept logging at the old threshold until restarted.
	s.logger.SetLevel(newCfg.Global.LogLevel)

	// The middleware chain is built once at startup, so the request-log flag
	// has to be swapped here rather than re-captured. Without this a panel
	// toggle would write the new value to disk and keep logging regardless.
	s.requestLog.Store(newCfg.Global.AccessLog.RequestLogEnabled())
	s.blockEmptyUA.Store(newCfg.Global.BlockEmptyUserAgent)

	// Likewise the RealIP trusted-proxy set: a removed proxy must stop being
	// believed and freshly synced Cloudflare ranges must start being (F1990).
	if s.realIPTrust != nil {
		s.realIPTrust.Set(realIPTrustedFrom(newCfg))
	}

	// global.rate_limit is the same story: the limiter was built from the
	// startup values, so a changed or newly enabled limit never took effect.
	if s.globalRL != nil {
		s.globalRL.set(newCfg.Global.RateLimit.Requests, newCfg.Global.RateLimit.Window.Duration)
	}

	// The multi-user auth manager captured the admin API key and the users.*
	// switches when it was built; without this a rotated key kept the old one
	// valid until restart (F2141).
	if s.authMgr != nil {
		s.authMgr.SetGlobalAPIKey(newCfg.Global.Admin.APIKey)
		s.authMgr.SetAllowLegacyPlaintextKey(newCfg.Global.Users.AllowLegacyPlaintextAPIKey)
		s.authMgr.SetSessionTTL(newCfg.Global.Users.SessionTTL)
	}
	// The admin API builds its own manager when users are enabled at runtime;
	// s.authMgr stays nil then, and that live manager kept the old key (F66400).
	if s.admin != nil {
		u := newCfg.Global.Users
		s.admin.ApplyAuthSettings(newCfg.Global.Admin.APIKey, u.AllowLegacyPlaintextAPIKey, u.SessionTTL)
	}

	// The alerter was built from the startup alerting settings; apply the new
	// ones so a changed destination or an enabled/disabled toggle takes effect
	// (F2860).
	if s.alerter != nil {
		a := newCfg.Global.Alerting
		s.alerter.Update(a.Enabled, a.WebhookURL, alertChannels(a))
	}

	// The backup manager copied its destinations at startup; apply the new
	// ones and the current set of domain content roots (F2861, F2862).
	if s.backupMgr != nil {
		s.backupMgr.Reconfigure(newCfg.Global.Backup)
		webRoot, domainsDir, roots := backupDomainPaths(newCfg, s.configPath)
		s.backupMgr.SetDomainPaths(webRoot, domainsDir, roots)
		// Start() applies the schedule once; a changed or removed one has to
		// follow the reload too (F2921).
		s.backupMgr.ApplySchedule(newCfg.Global.Backup.Cron, newCfg.Global.Backup.Schedule)
	}

	// Update vhosts
	s.vhosts.Update(newCfg.Domains)

	// Refresh the autoblock whitelist. Thresholds and durations still need a
	// restart — they are captured when the counters are built — but the
	// whitelist must track a reload, because that is where a freshly synced
	// set of Cloudflare edge ranges arrives. Blocking one of those takes the
	// site offline for everyone that edge serves, so it cannot wait.
	if s.autoblocker.Enabled() {
		s.autoblocker.SetWhitelist(autoBlockWhitelist(newCfg))
		s.autoblocker.SetFirewallSync(newCfg.Global.AutoBlock.FirewallSync)
	}

	// Update TLS domains
	s.tlsMgr.UpdateDomains(newCfg.Domains)

	// Rebuild every per-domain routing map (guards, rate limiters, rewrite
	// engines, image-opt chains) and swap them in. Shared with onDomainChange
	// so a per-domain security change takes effect the same way through either
	// path.
	middleware.SetGeoIPLookup(newCfg.Global.GeoIP.Provider, newCfg.Global.GeoIP.APIKey)
	s.rebuildDomainRouting(newCfg.Domains, newCfg.Global.TrustedProxies)
	s.applyPHPLimits(newCfg.Domains)

	// Rebuild proxy pools + balancers + health checkers against the new
	// config. Factored into rebuildProxyPools so onDomainChange (which
	// doesn't go through reload — it operates on in-memory state) can
	// reuse the same logic.
	s.rebuildProxyPools(newCfg.Domains)

	// Update bandwidth manager with new domain configs
	if s.bwMgr != nil {
		s.bwMgr.UpdateDomains(newCfg.Domains)
	}

	// Update webhook configs
	if s.webhookMgr != nil {
		s.webhookMgr.UpdateWebhooks(toWebhookConfigs(newCfg.Global.Webhooks))
	}

	// Update health monitor domains
	if s.monitor != nil {
		s.monitor.UpdateDomains(newCfg.Domains)
	}

	// Update stored config IN PLACE under write lock. The admin server
	// was constructed with a *config.Config pointer that it dereferences
	// for every read; if we swapped the pointer here (s.config = newCfg)
	// admin would keep reading the stale config, which means subsequent
	// domain CRUDs through the admin API would mutate a config no other
	// subsystem references and the vhost router would never see them —
	// every request to a freshly-created domain would 421.
	obtain := newAutoSSLHost(s.config.Domains, newCfg.Domains)
	*s.config = *newCfg
	if s.admin != nil {
		s.admin.SetAuditRecordIP(newCfg.Global.Audit.RecordIP)
	}
	// global.mcp.enabled was read once in New: a disabled MCP kept answering
	// /api/v1/mcp/* and an enabled one kept answering 503 until restart
	// (F68400). Applied under the admin config lock the handlers read it under.
	s.applyMCPEnabled(newCfg.Global.MCP.Enabled)
	// The live config now shares newCfg's Domains array, which admin writers
	// change in place, so copy what pruneDomainStats needs before unlocking.
	liveDomains := append([]config.Domain(nil), newCfg.Domains...)
	// Under the lock, so a preview created meanwhile is either checked against
	// the new domains or already stored here (F72200, F72201).
	s.dropRemovedDomainPreviews(liveDomains)
	unlock()

	// Domains and the api_key (which SFTP passwords derive from) may have
	// changed; refresh after unlock — refreshSFTPUsers takes the lock itself.
	s.refreshSFTPUsers()
	s.pruneDomainStats(liveDomains)

	// As a domain change through the API does: certificates for new auto-SSL
	// domains, and HTTPS when this is the first SSL domain (F72934).
	if obtain {
		go s.tlsMgr.ObtainCerts(s.ctx)
	}
	s.startTLSFor(liveDomains)
	applied()

	// Apps refresh — pick up any new YAML files in /etc/uwas/apps.d/
	// and start every enabled app that is not already running. Existing
	// running apps are left untouched; command/port changes still take
	// effect on an explicit Restart (the LoadAll contract).
	if s.appsMgr != nil {
		if _, skipErrs, err := s.appsMgr.LoadAll(); err != nil {
			s.logger.Warn("apps: reload failed", "error", err)
		} else {
			for _, se := range skipErrs {
				s.logger.Warn("apps: skipped invalid file during reload", "error", se)
			}
			// The pools above were built before these apps ran (F73500).
			s.startAppsAndResolve()
		}
	}

	s.logger.Info("config reloaded", "domains", len(newCfg.Domains))
	return nil
}

// newAutoSSLHost reports whether next has an auto-SSL hostname cur did not. Only
// then does a reload ask for certificates: reloads also follow app deploys, and
// retrying a failing host on each would use up the CA's rate limit.
func newAutoSSLHost(cur, next []config.Domain) bool {
	return slices.ContainsFunc(next, func(d config.Domain) bool {
		if d.SSL.Mode != "auto" {
			return false
		}
		i := slices.IndexFunc(cur, func(o config.Domain) bool { return o.Host == d.Host })
		return i < 0 || cur[i].SSL.Mode != "auto" ||
			slices.ContainsFunc(d.Aliases, func(a string) bool { return !slices.Contains(cur[i].Aliases, a) })
	})
}

// applyMCPEnabled builds the MCP server on first enable (it reads the live
// config, so it survives reloads) and hands it to the admin API, or withdraws
// it so the MCP endpoints answer 503. After startup the caller holds the admin
// config write lock (reload).
func (s *Server) applyMCPEnabled(enabled bool) {
	if enabled && s.mcp == nil {
		s.mcp = mcp.New(s.config, s.logger, s.metrics)
		if s.cache != nil {
			s.mcp.SetCache(s.cache)
		}
	}
	if s.admin == nil {
		return
	}
	if enabled {
		s.admin.SetMCP(s.mcp)
	} else {
		s.admin.SetMCP(nil)
	}
}
