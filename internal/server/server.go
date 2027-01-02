package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/quic-go/quic-go/http3"
	"golang.org/x/crypto/bcrypt"

	"github.com/uwaserver/uwas/internal/admin"
	"github.com/uwaserver/uwas/internal/alerting"
	"github.com/uwaserver/uwas/internal/analytics"
	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/autoblock"
	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/bandwidth"
	"github.com/uwaserver/uwas/internal/build"
	"github.com/uwaserver/uwas/internal/cache"
	cfintegration "github.com/uwaserver/uwas/internal/cloudflare"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/cronjob"
	"github.com/uwaserver/uwas/internal/database"
	"github.com/uwaserver/uwas/internal/deploy"
	"github.com/uwaserver/uwas/internal/domainroot"
	"github.com/uwaserver/uwas/internal/domainutil"
	"github.com/uwaserver/uwas/internal/firewall"
	fcgihandler "github.com/uwaserver/uwas/internal/handler/fastcgi"
	proxyhandler "github.com/uwaserver/uwas/internal/handler/proxy"
	"github.com/uwaserver/uwas/internal/handler/static"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/mcp"
	"github.com/uwaserver/uwas/internal/metrics"
	"github.com/uwaserver/uwas/internal/middleware"
	"github.com/uwaserver/uwas/internal/monitor"
	"github.com/uwaserver/uwas/internal/notify"
	"github.com/uwaserver/uwas/internal/pathmatch"
	"github.com/uwaserver/uwas/internal/phpmanager"
	"github.com/uwaserver/uwas/internal/preview"
	"github.com/uwaserver/uwas/internal/rewrite"
	"github.com/uwaserver/uwas/internal/rlimit"
	"github.com/uwaserver/uwas/internal/router"
	"github.com/uwaserver/uwas/internal/sftpserver"
	uwastls "github.com/uwaserver/uwas/internal/tls"
	"github.com/uwaserver/uwas/internal/watchdog"
	"github.com/uwaserver/uwas/internal/webhook"
)

// Server is the main UWAS server that orchestrates all modules.
type Server struct {
	config     *config.Config
	configMu   sync.RWMutex
	configPath string
	logger     *logger.Logger
	vhosts     *router.VHostRouter
	static     *static.Handler
	php        *fcgihandler.Handler
	proxy      *proxyhandler.Handler
	tlsMgr     *uwastls.Manager
	phpMgr     *phpmanager.Manager
	cache      *cache.Engine
	metrics    *metrics.Collector
	analytics  *analytics.Collector
	admin      *admin.Server
	mcp        *mcp.Server
	monitor    *monitor.Monitor
	handler    http.Handler // compiled middleware chain
	// requestLog mirrors global.access_log.enabled. The chain above is
	// built once, so the AccessLog middleware reads this instead of a
	// captured bool and reload can flip it without a restart.
	requestLog atomic.Bool
	// blockEmptyUA mirrors global.block_empty_user_agent, for the same reason.
	blockEmptyUA atomic.Bool
	// realIPTrust is the RealIP middleware's trusted-proxy set; reload
	// replaces it so trusted_proxies and the Cloudflare ranges follow the
	// config instead of staying frozen at startup (F1990).
	realIPTrust *middleware.RealIPTrust
	// globalRL is the swappable global.rate_limit stage of the chain.
	globalRL *globalRateLimit
	httpSrv  *http.Server
	httpsMu  sync.Mutex // guards dynamic HTTPS startup and shutdown access to httpsSrv (F72706)
	httpsSrv *http.Server
	h3srv    *http3.Server
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup

	alerter     *alerting.Alerter
	backupMgr   *backup.BackupManager
	bwMgr       *bandwidth.Manager
	phpMissing  map[missingPHP]bool // written by autoAssignPHP at startup only
	cronMonitor *cronjob.Monitor
	webhookMgr  *webhook.Manager
	authMgr     *auth.Manager
	sftpSrv     *sftpserver.Server
	// adminListen is the address the admin API binds, fixed when it is built.
	// Start refuses an exposed combination only once, so a reload checks the
	// credentials it applies against this address, not the one a hand-edited
	// file now names: the listener stays where it is (F16200).
	adminListen string
	// sftpMu serializes SFTP user-table rebuilds (startup, domain change,
	// reload) and guards sftpHashes, the bcrypt hash cache keyed by host.
	sftpMu sync.Mutex

	// pruneMu guards cacheHosts, the host set of the previous domain
	// snapshot, so pruneDomainStats can tell which hosts were removed (F2680).
	pruneMu    sync.Mutex
	cacheHosts map[string]struct{}
	// Keep configured ports distinct here. Only the purge tag drops the port.
	// cacheSigs holds, per normalized host, a fingerprint of the settings that
	// decide what a cached response contains, so a change to them can drop the
	// host's entries (F11100).
	cacheSigs  map[string]string
	sftpHashes map[string]sftpHashEntry
	// routeMu guards all per-domain routing maps below (proxy pools/balancers/
	// breakers/mirrors/canaries/health-checkers, rewriteCache, the *Guards, the
	// rate limiters and image-opt chains). reload()/rebuildProxyPools() swap
	// these maps while request goroutines read them; without this lock that is a
	// data race on the map header.
	routeMu         sync.RWMutex
	proxyPools      map[string]*proxyhandler.UpstreamPool
	proxyBalancers  map[string]proxyhandler.Balancer
	proxyHealthChks map[string]*proxyhandler.HealthChecker
	proxyMirrors    map[string]*proxyhandler.Mirror
	proxyBreakers   map[string]*proxyhandler.CircuitBreaker
	proxyCanaries   map[string]*proxyhandler.CanaryRouter

	unknownHosts *router.UnknownHostTracker
	previews     *preview.Store // website preview links (#124)

	// revalidating marks cache keys with a background refresh in flight, so a
	// stale entry on a busy URL triggers one origin request rather than one
	// per concurrent visitor.
	revalidating sync.Map

	// revalActive counts background refreshes in flight (maxConcurrentRevalidations).
	revalActive atomic.Int32

	securityStats *middleware.SecurityStats

	// longPathLogAt and longPathSuppressed rate-limit the log line for a 414
	// (see requestPathGate): at most one a second, with the number held back.
	longPathLogAt      atomic.Int64
	longPathSuppressed atomic.Int64

	cloudflareIPs *cfintegration.IPSet

	// autoblocker turns repeated abuse from one source into a socket-level
	// block. It is fed from two directions: the guard listener on every
	// connection, and securityStats on every request-layer rejection.
	autoblocker *autoblock.Blocker

	// dog probes our own listener and reports liveness to systemd, so a
	// wedged-but-running process becomes a restart instead of a silent outage.
	dog *watchdog.Watchdog

	// htaccessCache caches parsed .htaccess rewrite rules keyed by domain root.
	// Invalidated on config reload. Lazy-initialized in getHtaccessRuleSet.
	// The original V1 cache ([]*rewrite.Rule) was replaced by *htaccessCacheEntry
	// which also carries headers, expires, ErrorDocument, and a pre-built
	// rewrite.Engine. The V1 field was removed once the migration was complete.
	htaccessCacheMu sync.RWMutex
	htaccessCache   map[string]*htaccessCacheEntry

	// rewriteCache caches pre-compiled rewrite rules keyed by domain host.
	// Invalidated on config reload.
	rewriteCache map[string]*rewrite.Engine

	// connLimiter is a semaphore channel that limits concurrent connections.
	// Nil when max_connections is 0 (unlimited).
	connLimiter chan struct{}

	// domainChains holds pre-compiled per-domain IP ACL middleware.
	// Deprecated path retained only as a fallback; the hot path now uses
	// ipACLGuards / geoGuards / corsGuards predicates directly.
	domainChains map[string]middleware.Middleware
	// geoChains holds pre-compiled per-domain GeoIP middleware.
	geoChains map[string]middleware.Middleware

	// ipACLGuards / geoGuards / corsGuards / wafGuards are the
	// predicate-form (refactor.md P2/P3) of the per-domain middlewares.
	// They are called directly in handleRequest without wrapping a
	// one-shot http.Handler, saving the closure + handler allocations
	// that the old chain-with-passed-bool pattern incurred on every
	// matching request. Nil entry means "no rules for this domain".
	ipACLGuards map[string]func(http.ResponseWriter, *http.Request) bool
	geoGuards   map[string]func(http.ResponseWriter, *http.Request) bool
	corsGuards  map[string]func(http.ResponseWriter, *http.Request) bool
	wafGuards   map[string]func(http.ResponseWriter, *http.Request) bool

	// domainRateLimiters holds pre-compiled per-domain rate limiters.
	domainRateLimiters map[string]*middleware.RateLimiter

	// imageOptChains holds pre-compiled per-domain image optimization middleware.
	imageOptChains map[string]middleware.Middleware

	// domainLogs writes per-domain access log files.
	domainLogs *domainLogManager

	// esiProcessor handles Edge Side Includes fragment assembly.
	esiProcessor *cache.ESIProcessor

	// locationLimiters holds per-location rate limit counters.
	locationLimiters sync.Map

	// appsMgr supervises standalone apps (Node, Python, Ruby, Go,
	// Docker). Apps are keyed by name and persisted under
	// /etc/uwas/apps.d/<name>.yaml; domains reach them via reverse
	// proxy with `apps://<name>` upstreams.
	appsMgr *apps.Manager
	// appStarts has a channel for every round of app starts, of the boot or of a
	// reload, that may still be in flight; it is closed when the round is done
	// (F73501, F73525).
	appStartsMu sync.Mutex
	appStarts   []<-chan struct{}

	// cfgLock/persistLock are the admin API's config locks when it is
	// enabled. Admin and server mutate the same *config.Config, so both must
	// use one lock; cfgMu() returns the shared one (F691).
	cfgLock     *sync.RWMutex
	persistLock *sync.Mutex
	// domainApplyMu is held from reading the domain list until every subsystem
	// has it. Overlapping domain changes and reloads otherwise finished in any
	// order and an older list could be applied last (F72929). Taken before the
	// config locks.
	domainApplyMu sync.Mutex
	// renewalOnce starts the certificate renewal loop once (F72933).
	renewalOnce sync.Once
}

// locationProxyTimeout bounds the wait for a location upstream's response
// headers, and then the silence between body reads (F7504).
const locationProxyTimeout = 30 * time.Second

type locationClientKey struct {
	allowPrivate       bool
	insecureSkipVerify bool
	timeout            time.Duration
}

// locationClients holds one client per (policy, timeout): a Transport per
// request never reused a connection and left each one idle and open (F7501).
var locationClients sync.Map

// locationProxyClient returns the shared client for locations[].proxy_pass.
// It mirrors domain reverse-proxy SSRF policy through the dial-time
// ProxyDialControl. Redirects are the browser's to follow: following them here
// swallowed the 3xx, turned a POST into a GET and dropped the redirect's
// Set-Cookie (F7500). There is deliberately no Client.Timeout, which bounds the
// whole exchange and cut streams that were still delivering data (F7504):
// timeout bounds the response headers, and the caller bounds body silence.
func locationProxyClient(allowPrivate, insecureSkipVerify bool, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	key := locationClientKey{allowPrivate, insecureSkipVerify, timeout}
	if c, ok := locationClients.Load(key); ok {
		return c.(*http.Client)
	}
	c := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext: (&net.Dialer{
				Timeout: timeout,
				Control: config.ProxyDialControl(allowPrivate),
			}).DialContext,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: insecureSkipVerify, // #nosec G402 -- explicit per-domain operator opt-in (F73395)
			},
			ResponseHeaderTimeout:  timeout,
			MaxResponseHeaderBytes: proxyhandler.MaxResponseHeaderBytes,
			MaxIdleConns:           100,
			MaxIdleConnsPerHost:    16,
			IdleConnTimeout:        90 * time.Second,
		},
	}
	actual, _ := locationClients.LoadOrStore(key, c)
	return actual.(*http.Client)
}

// phpCacheableStaticExts is the set of file extensions whose responses are
// safe to cache on a PHP-typed domain. PHP requests themselves are always
// dynamic and bypass the cache; only requests for these static asset
// extensions enter the cache path. Lifted to package scope so we don't
// allocate a new map on every cacheable-eligible request (was P4).
var phpCacheableStaticExts = map[string]bool{
	".css":   true,
	".js":    true,
	".png":   true,
	".jpg":   true,
	".jpeg":  true,
	".gif":   true,
	".svg":   true,
	".ico":   true,
	".webp":  true,
	".avif":  true,
	".woff":  true,
	".woff2": true,
	".ttf":   true,
	".eot":   true,
	".mp4":   true,
	".webm":  true,
	".pdf":   true,
	".zip":   true,
}

// New creates a fully initialized server from config.
func New(cfg *config.Config, log *logger.Logger) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	m := metrics.New()
	logConfigWarnings(log, cfg)

	// Cache engine
	var cacheEngine *cache.Engine
	if cfg.Global.Cache.Enabled {
		cacheEngine = cache.NewEngine(
			ctx,
			int64(cfg.Global.Cache.MemoryLimit),
			cfg.Global.Cache.DiskPath,
			int64(cfg.Global.Cache.DiskLimit),
			log,
		)
		cacheEngine.SetVaryHeaders(cfg.Global.Cache.VaryByHeaders)
		cacheEngine.SetVaryByQuery(cfg.Global.Cache.QueryVaries())

		// L3: Redis cache
		if cfg.Global.Cache.Redis.Enabled {
			redisCache, err := cache.NewRedisCache(cfg.Global.Cache.Redis, log)
			if redisCache != nil {
				cacheEngine.SetRedis(redisCache)
			}
			if err != nil {
				log.Warn("Redis cache not available yet; it is used as soon as it answers", "error", err)
			} else if redisCache != nil {
				log.Info("Redis L3 cache enabled", "addr", cfg.Global.Cache.Redis.Addr)
			}
		}
	}

	// Alerting engine
	alerter := alerting.New(cfg.Global.Alerting.Enabled, cfg.Global.Alerting.WebhookURL,
		alertChannels(cfg.Global.Alerting), log)

	s := &Server{
		config:          cfg,
		logger:          log,
		vhosts:          router.NewVHostRouter(cfg.Domains),
		static:          static.NewWithFileCache(cfg.Global.StaticCache),
		php:             fcgihandler.New(log),
		proxy:           proxyhandler.New(log),
		tlsMgr:          uwastls.NewManager(cfg.Global.ACME, cfg.Domains, log),
		cache:           cacheEngine,
		metrics:         m,
		analytics:       analytics.New(),
		alerter:         alerter,
		ctx:             ctx,
		cancel:          cancel,
		proxyPools:      make(map[string]*proxyhandler.UpstreamPool),
		proxyBalancers:  make(map[string]proxyhandler.Balancer),
		proxyHealthChks: make(map[string]*proxyhandler.HealthChecker),
		proxyMirrors:    make(map[string]*proxyhandler.Mirror),
		proxyBreakers:   make(map[string]*proxyhandler.CircuitBreaker),
		proxyCanaries:   make(map[string]*proxyhandler.CanaryRouter),
		unknownHosts:    router.NewUnknownHostTracker(),
		previews:        preview.NewStore(),
		securityStats:   middleware.NewSecurityStats(),
		cloudflareIPs:   cfintegration.NewIPSet(),
		htaccessCache:   make(map[string]*htaccessCacheEntry),
		rewriteCache:    make(map[string]*rewrite.Engine),
		domainLogs:      newDomainLogManager(),
	}

	// atomic.Bool zero-values to false, which would mean "no request log" —
	// the opposite of what an absent access_log block has always meant.
	s.requestLog.Store(cfg.Global.AccessLog.RequestLogEnabled())
	s.blockEmptyUA.Store(cfg.Global.BlockEmptyUserAgent)

	// Pre-compile rewrite rules for each domain.
	for _, d := range cfg.Domains {
		if len(d.Rewrites) == 0 {
			continue
		}
		var cfgRewrites []rewrite.ConfigRewrite
		for _, rw := range d.Rewrites {
			cfgRewrites = append(cfgRewrites, rewrite.ConfigRewrite{
				Match: rw.Match, To: rw.To, Status: rw.Status,
				Conditions: rw.Conditions, Flags: rw.Flags,
			})
		}
		rules := rewrite.ConvertConfigRewrites(cfgRewrites)
		if len(rules) > 0 {
			engine := rewrite.NewEngine(rules)
			engine.SinglePass = true // one pass, as in Apache (F73260)
			s.rewriteCache[d.Host] = engine
		}
	}

	// Admin API
	if cfg.Global.Admin.Enabled {
		s.adminListen = cfg.Global.Admin.Listen
		if s.adminListen == "" {
			s.adminListen = "127.0.0.1:9443" // the admin API's own default
		}
		s.admin = admin.New(cfg, log, m)
		s.cfgLock, s.persistLock = s.admin.ConfigLocks()
		if cacheEngine != nil {
			s.admin.SetCache(cacheEngine)
		}
		s.admin.SetReloadFunc(s.reload)
		s.admin.SetAnalytics(s.analytics)
		s.admin.SetAlerter(alerter)

		// Initialize multi-user auth if enabled
		if cfg.Global.Users.Enabled {
			authMgr, err := auth.NewManager(cfg.Global.WebRoot, cfg.Global.Admin.APIKey)
			if err != nil {
				log.Error("failed to init multi-user auth manager", "error", err)
			} else {
				s.authMgr = authMgr
				s.authMgr.SetAllowLegacyPlaintextKey(cfg.Global.Users.AllowLegacyPlaintextAPIKey)
				s.authMgr.SetSessionTTL(cfg.Global.Users.SessionTTL)
				s.authMgr.SetAuditRecorder(s.admin.RecordAuditR)
				s.admin.SetAuthManager(s.authMgr)
				log.Info("multi-user auth enabled",
					"allow_reseller", cfg.Global.Users.AllowReseller,
					"allow_legacy_plaintext_api_key", cfg.Global.Users.AllowLegacyPlaintextAPIKey,
				)
			}
		}
	}

	// TLS manager + unknown host tracker + domain change callback → admin
	if s.admin != nil {
		s.admin.SetTLSManager(s.tlsMgr)
		s.admin.SetUnknownHostTracker(s.unknownHosts)
		s.admin.SetPreviewStore(s.previews)
		s.admin.SetSecurityStats(s.securityStats)
		s.admin.SetOnDomainChange(func() {
			defer func() {
				if r := recover(); r != nil {
					s.logger.Error("panic in onDomainChange", "panic", r)
				}
			}()
			s.domainApplyMu.Lock()
			defer s.domainApplyMu.Unlock()
			// Admin and server share the same *config.Config pointer,
			// so config.Domains is already updated. Sync all subsystems.
			//
			// Copy the domains (and their alias lists) under the lock: the
			// slice header shares the live backing array, which admin writers
			// rewrite in place, so walking it after RUnlock raced them (F700).
			s.cfgMu().RLock()
			domains := make([]config.Domain, len(s.config.Domains))
			copy(domains, s.config.Domains)
			for i := range domains {
				domains[i].Aliases = append([]string(nil), domains[i].Aliases...)
			}
			trustedProxies := s.config.Global.TrustedProxies
			var bkWebRoot, bkDomainsDir string
			var bkRoots []string
			if s.backupMgr != nil {
				bkWebRoot, bkDomainsDir, bkRoots = backupDomainPaths(s.config, s.configPath)
			}
			s.cfgMu().RUnlock()

			// A domain added or removed through the panel changes what a
			// backup must archive; without this its content was missing from
			// every backup until restart (F2862).
			if s.backupMgr != nil {
				s.backupMgr.SetDomainPaths(bkWebRoot, bkDomainsDir, bkRoots)
			}

			s.vhosts.Update(domains)

			// Rebuild per-domain guards/rate-limiters/etc. so a security
			// change made through the panel (rate_limit — including disabling
			// it — WAF, IP lists, geo, CORS) takes effect immediately instead
			// of only after a full restart.
			s.rebuildDomainRouting(domains, trustedProxies)
			s.applyPHPLimits(domains)
			s.tlsMgr.UpdateDomains(domains)
			if s.bwMgr != nil {
				s.bwMgr.UpdateDomains(domains)
			}
			// Keep the uptime monitor in step: probe added domains and
			// stop probing (and reporting) deleted ones (F811).
			if s.monitor != nil {
				s.monitor.UpdateDomains(domains)
			}
			// Obtain certs for any new auto-SSL domains.
			go s.tlsMgr.ObtainCerts(s.ctx)

			// Rebuild proxy pools (+ circuit breakers, canaries,
			// mirrors) against the in-memory config. Operates on
			// the live domains slice — no disk roundtrip — so a
			// brand-new domain whose YAML hasn't been persisted yet
			// still gets a working pool. Without this, every
			// request to a newly-added type=proxy domain 502s
			// because the proxy handler has no upstream.
			s.rebuildProxyPools(domains)

			// A deleted domain must lose its SFTP login now, not at restart.
			s.refreshSFTPUsers()

			// ...and its analytics, so a re-added hostname starts empty.
			s.pruneDomainStats(domains)

			// Start HTTPS listener dynamically if a new SSL domain was added
			// and HTTPS isn't running yet (synchronized inside startHTTPS, F72706).
			s.startTLSFor(domains)
		})
	}

	// Tell the per-domain stats which hosts are configured (F73024).
	hosts := make([]string, 0, len(cfg.Domains))
	for _, d := range cfg.Domains {
		hosts = append(hosts, d.Host)
	}
	s.analytics.RetainHosts(hosts)
	s.metrics.RetainDomains(hosts)

	s.cacheHosts = make(map[string]struct{}, len(cfg.Domains))
	s.cacheSigs = make(map[string]string, len(cfg.Domains))
	for _, d := range cfg.Domains {
		h := domainutil.NormalizeDomainHostname(d.Host)
		s.cacheHosts[h] = struct{}{}
		s.cacheSigs[h] = domainContentSig(d)
	}

	// Uptime monitor
	s.monitor = monitor.New(cfg.Domains, log)
	s.monitor.SetOnDown(func(host, reason string) {
		s.alerter.Alert(alerting.Alert{
			Level:   "critical",
			Type:    "domain_down",
			Host:    host,
			Message: "site is down: " + reason,
		})
	})
	if s.admin != nil {
		s.admin.SetMonitor(s.monitor)
	}

	// Automatic source-IP blocking
	s.autoblocker = newAutoBlocker(cfg, log)
	if s.autoblocker.Enabled() {
		s.securityStats.SetObserver(s.autoblocker.RecordHTTP)
	}
	if s.admin != nil {
		s.admin.SetAutoBlocker(s.autoblocker)
	}

	// ESI processor (requires cache engine + server as fragment fetcher)
	if cacheEngine != nil {
		cacheEngine.SetSiteKey(s.portSiteOf)
		s.esiProcessor = cache.NewESIProcessor(cacheEngine, s, log, 3)
	}

	// Apps — first-class objects independent of domains. Live in
	// /etc/uwas/apps.d/<name>.yaml; domains reach them via reverse
	// proxy with `apps://<name>` upstreams. The pre-v0.6 domain-keyed
	// supervisor (internal/appmanager) was removed in v0.6.0.
	s.appsMgr = apps.NewManager(nil, log)
	if loaded, skipErrs, err := s.appsMgr.LoadAll(); err != nil {
		log.Warn("apps: load failed (continuing without standalone apps)", "error", err)
	} else {
		for _, se := range skipErrs {
			log.Warn("apps: skipped invalid file", "error", se)
		}
		log.Info("apps: loaded", "count", len(loaded))
	}

	if s.admin != nil {
		s.admin.SetAppsManager(s.appsMgr)
	}

	// Deploy manager (git clone → build → restart)
	deployMgr := deploy.New(log)
	if s.admin != nil {
		s.admin.SetDeployManager(deployMgr)
	}

	// PHP Manager — detect, auto-assign to PHP domains, start all
	s.phpMgr = phpmanager.New(log)
	if configHasPHPDomains(cfg) {
		s.phpMgr.Detect()
		s.autoAssignPHP(s.phpMgr, cfg)
	}
	// After autoAssignPHP, which fills in the addresses PHP domains use.
	s.php.SetDomains(cfg.Domains)
	if s.admin != nil {
		s.admin.SetPHPManager(s.phpMgr)
	}

	// Backup manager
	if cfg.Global.Backup.Enabled {
		s.backupMgr = backup.New(cfg.Global.Backup, log)
		if s.admin != nil {
			s.admin.SetBackupManager(s.backupMgr)
		}
	}

	// Bandwidth manager
	s.bwMgr = bandwidth.NewManager(cfg.Domains)
	if s.admin != nil {
		s.admin.SetBandwidthManager(s.bwMgr)
	}

	// Cron job monitor
	s.cronMonitor = cronjob.NewMonitor(cfg.Global.WebRoot)
	if s.cronMonitor != nil && s.admin != nil {
		s.admin.SetCronMonitor(s.cronMonitor)
	}

	// Webhook manager
	s.webhookMgr = webhook.NewManager(cfg.Global.WebRoot, log)
	s.webhookMgr.UpdateWebhooks(toWebhookConfigs(cfg.Global.Webhooks))
	if s.admin != nil {
		s.admin.SetWebhookManager(s.webhookMgr)
	}

	// Wire bandwidth alerts → alerter + webhook
	s.bwMgr.SetAlertFunc(func(host, limitType string, current, limit int64) {
		s.alerter.Alert(alerting.Alert{
			Level:   "warning",
			Type:    "bandwidth_" + limitType,
			Host:    host,
			Message: fmt.Sprintf("bandwidth %s: %d/%d bytes", limitType, current, limit),
		})
	})

	// Wire cron failure alerts → alerter + webhook
	s.cronMonitor.SetAlertFunc(func(domain, command, output string, exitCode int) {
		s.alerter.Alert(alerting.Alert{
			Level:   "warning",
			Type:    "cron_failed",
			Host:    domain,
			Message: fmt.Sprintf("cron job failed: %s (exit %d)", command, exitCode),
		})
		s.webhookMgr.Fire(webhook.EventCronFailed, map[string]any{
			"domain":    domain,
			"command":   command,
			"exit_code": exitCode,
			"output":    output,
		})
	})

	// Wire TLS cert renewed → webhook
	s.tlsMgr.SetOnCertRenewed(func(host string) {
		s.webhookMgr.Fire(webhook.EventCertRenewed, map[string]any{
			"host": host,
		})
	})

	// Wire TLS cert expiry (renewal failed, or not ours to renew) → alerter + webhook
	s.tlsMgr.SetOnCertExpiry(func(host string, daysLeft int) {
		s.alerter.Alert(alerting.Alert{
			Level:   "critical",
			Type:    "cert_expiry",
			Host:    host,
			Message: certExpiryMessage(daysLeft, s.tlsMgr.RenewsCert(host)),
		})
		s.webhookMgr.Fire(webhook.EventCertExpiry, map[string]any{
			"host":      host,
			"days_left": daysLeft,
		})
	})

	// Wire PHP crash → alerter + webhook
	s.phpMgr.SetOnCrash(func(domain string) {
		s.alerter.Alert(alerting.Alert{
			Level:   "critical",
			Type:    "php_crashed",
			Host:    domain,
			Message: fmt.Sprintf("PHP process crashed for %s, auto-restarting", domain),
		})
		s.webhookMgr.Fire(webhook.EventPHPCrashed, map[string]any{
			"domain": domain,
		})
	})

	// Wire scheduled backup events → alerter + webhook
	if s.backupMgr != nil {
		s.backupMgr.SetOnBackup(s.onScheduledBackup)
	}

	// MCP server
	s.applyMCPEnabled(cfg.Global.MCP.Enabled)

	// Proxy pools per domain
	for _, d := range cfg.Domains {
		if d.Type != "proxy" || len(d.Proxy.Upstreams) == 0 {
			continue
		}
		var ups []proxyhandler.UpstreamConfig
		for _, u := range d.Proxy.Upstreams {
			ups = append(ups, proxyhandler.UpstreamConfig{Address: s.resolveAppsUpstream(u.Address), Weight: u.Weight})
		}
		s.proxyPools[d.Host] = proxyhandler.NewUpstreamPool(ups)
		s.proxyBalancers[d.Host] = proxyhandler.NewBalancerFor(d.Proxy, s.logger)

		if d.Proxy.HealthCheck.Path != "" {
			hc := proxyhandler.NewHealthChecker(s.proxyPools[d.Host], proxyhandler.HealthConfig{
				Path:               d.Proxy.HealthCheck.Path,
				Interval:           d.Proxy.HealthCheck.Interval.Duration,
				Timeout:            d.Proxy.HealthCheck.Timeout.Duration,
				Threshold:          d.Proxy.HealthCheck.Threshold,
				Rise:               d.Proxy.HealthCheck.Rise,
				AllowPrivate:       d.Proxy.AllowPrivateUpstreams,
				InsecureSkipVerify: d.Proxy.InsecureSkipVerify,
				GRPC:               d.Proxy.GRPC,
			}, log)
			hc.Start(ctx)
			s.proxyHealthChks[d.Host] = hc
		}

		// Circuit breaker
		if d.Proxy.CircuitBreaker.Threshold > 0 {
			s.proxyBreakers[d.Host] = proxyhandler.NewCircuitBreaker(
				d.Proxy.CircuitBreaker.Threshold,
				d.Proxy.CircuitBreaker.Timeout.Duration,
			)
		}

		// Canary routing
		if d.Proxy.Canary.Enabled && len(d.Proxy.Canary.Upstreams) > 0 {
			s.proxyCanaries[d.Host] = proxyhandler.NewCanaryRouter(d.Proxy.Canary, d.Proxy.Algorithm, log)
			if hc := s.startCanaryHealth(d.Proxy, s.proxyCanaries[d.Host]); hc != nil {
				s.proxyHealthChks[canaryHealthKey(d.Host)] = hc
			}
		}

		// Request mirroring
		if d.Proxy.Mirror.Enabled && d.Proxy.Mirror.Backend != "" {
			s.proxyMirrors[d.Host] = proxyhandler.NewMirror(proxyhandler.MirrorConfig{
				Enabled:               d.Proxy.Mirror.Enabled,
				Backend:               d.Proxy.Mirror.Backend,
				Percent:               d.Proxy.Mirror.Percent,
				MaxBodyBytes:          d.Proxy.Mirror.MaxBodyBytes,
				AllowPrivateUpstreams: d.Proxy.AllowPrivateUpstreams,
			}, log)
		}
	}

	// Per-domain IP ACL: precompile both the legacy chain form (used by
	// any out-of-band middleware composition) and the predicate-form
	// guard the hot path uses (refactor.md P2/P3).
	s.domainChains = make(map[string]middleware.Middleware)
	s.ipACLGuards = make(map[string]func(http.ResponseWriter, *http.Request) bool)
	for _, d := range cfg.Domains {
		if len(d.Security.IPWhitelist) > 0 || len(d.Security.IPBlacklist) > 0 {
			cfg := middleware.IPACLConfig{
				Whitelist: d.Security.IPWhitelist,
				Blacklist: d.Security.IPBlacklist,
			}
			s.domainChains[d.Host] = middleware.IPACL(cfg)
			s.ipACLGuards[d.Host] = middleware.IPACLGuard(cfg)
		}
	}

	// Per-domain GeoIP, same precompile-both-forms pattern.
	middleware.SetGeoIPLookup(cfg.Global.GeoIP.Provider, cfg.Global.GeoIP.APIKey)
	s.geoChains = make(map[string]middleware.Middleware)
	s.geoGuards = make(map[string]func(http.ResponseWriter, *http.Request) bool)
	for _, d := range cfg.Domains {
		if len(d.Security.GeoBlockCountries) > 0 || len(d.Security.GeoAllowCountries) > 0 {
			cfg := middleware.GeoIPConfig{
				BlockedCountries: d.Security.GeoBlockCountries,
				AllowedCountries: d.Security.GeoAllowCountries,
			}
			s.geoChains[d.Host] = middleware.GeoIP(cfg)
			s.geoGuards[d.Host] = middleware.GeoIPGuard(cfg)
		}
	}

	// Per-domain CORS + WAF guards. These were rebuilt per-request in
	// handleRequest; precompile here so we only pay the construction
	// cost once per config load (refactor.md P2).
	s.corsGuards = make(map[string]func(http.ResponseWriter, *http.Request) bool)
	s.wafGuards = make(map[string]func(http.ResponseWriter, *http.Request) bool)
	for _, d := range cfg.Domains {
		if d.CORS.Enabled {
			s.corsGuards[d.Host] = middleware.CORSGuard(middleware.CORSConfig{
				AllowedOrigins:   d.CORS.AllowedOrigins,
				AllowedMethods:   d.CORS.AllowedMethods,
				AllowedHeaders:   d.CORS.AllowedHeaders,
				AllowCredentials: d.CORS.AllowCredentials,
				MaxAge:           d.CORS.MaxAge,
			})
		}
		if d.Security.WAF.Enabled {
			// security.waf.rules was never read, so every WAF-enabled domain
			// has been getting every family whatever it listed. Honouring the
			// list now narrows coverage for anyone who set one — say which
			// families are left rather than letting protection shrink
			// silently on upgrade.
			if len(d.Security.WAF.Rules) > 0 {
				s.logger.Warn("security.waf.rules now selects which WAF families run; the others are no longer checked for this domain",
					"domain", d.Host, "enabled", d.Security.WAF.Rules)
				for _, r := range d.Security.WAF.Rules {
					if !middleware.KnownWAFRule(r) {
						s.logger.Warn("unknown security.waf.rules entry ignored",
							"domain", d.Host, "rule", r, "known", middleware.WAFRuleNames())
					}
				}
			}
			s.wafGuards[d.Host] = middleware.DomainWAFGuard(log, d.Security.WAF.BypassPaths, d.Security.WAF.Rules, s.securityStats)
		}
	}

	// access_log.format was ignored until now, so a config may carry a value
	// this writer does not render. Say so once, here, instead of rejecting it
	// at load: Load() calls Validate and serve refuses to start on the error,
	// which would take a running site down over a field that did nothing.
	for _, d := range cfg.Domains {
		if d.AccessLog.Path != "" && !KnownAccessLogFormat(d.AccessLog.Format) {
			s.logger.Warn("unknown access_log.format; writing the default clf line",
				"domain", d.Host, "format", d.AccessLog.Format)
		}
		if d.AccessLog.BufferSize < 0 {
			s.logger.Warn("negative access_log.buffer_size ignored; the log is unbuffered",
				"domain", d.Host, "buffer_size", d.AccessLog.BufferSize)
		}
	}

	// type=app is deprecated: dispatchHandler answers it with a 502 naming
	// the replacement. Validation still accepts it — removing it would stop
	// an existing config from loading — so without this the operator only
	// finds out when traffic arrives. The app: block goes with it: nothing
	// starts a process from a domain's own app config, and merge.go copying
	// the fields around is not the same as using them.
	for _, d := range cfg.Domains {
		if d.Type == string(config.DomainTypeApp) {
			s.logger.Warn("domain type=app is no longer supported and will answer 502; "+
				"create an app under /api/v1/apps and route this domain with type=proxy and an apps://<name> upstream",
				"domain", d.Host)
			continue
		}
		if d.App.Command != "" || d.App.Runtime != "" || d.App.WorkDir != "" {
			s.logger.Warn("domain app: block is ignored — no process is started from it; "+
				"use /api/v1/apps and an apps://<name> upstream instead",
				"domain", d.Host)
		}
	}

	// Per-domain rate limiters
	s.domainRateLimiters = buildDomainRateLimiters(ctx, cfg.Domains, s.config.Global.TrustedProxies, s.logger)

	// Per-domain image optimization
	s.imageOptChains = make(map[string]middleware.Middleware)
	for _, d := range cfg.Domains {
		if d.ImageOptimization.Enabled && d.Root != "" {
			s.imageOptChains[d.Host] = middleware.ImageOptimization(middleware.ImageOptConfig{
				Enabled: true,
				Formats: d.ImageOptimization.Formats,
			}, d.Root)
		}
	}

	// Connection limiter (semaphore-based)
	if cfg.Global.MaxConnections > 0 {
		s.connLimiter = make(chan struct{}, cfg.Global.MaxConnections)
	}

	// Build middleware chain with all middleware
	s.handler = s.buildMiddlewareChain()

	return s
}

// SetConfigPath stores the config file path for reload support and config editor.
// onScheduledBackup reports the outcome of a scheduled backup. Nobody watches
// it run, so one that failed or lacks something raises an alert (F73782).
func (s *Server) onScheduledBackup(info *backup.BackupInfo, err error) {
	if err != nil {
		s.alerter.Alert(alerting.Alert{
			Level:   "critical",
			Type:    "backup_failed",
			Message: "scheduled backup failed: " + err.Error(),
		})
		s.webhookMgr.Fire(webhook.EventBackupFailed, map[string]any{
			"error": err.Error(),
		})
	} else if info != nil {
		if info.Incomplete {
			s.alerter.Alert(alerting.Alert{
				Level:   "warning",
				Type:    "backup_incomplete",
				Message: "scheduled backup " + info.Name + " is incomplete: " + strings.Join(info.Warnings, "; "),
			})
		}
		s.webhookMgr.Fire(webhook.EventBackupCompleted, map[string]any{
			"name": info.Name,
			"size": info.Size,
		})
	}
}

// backupDomainPaths returns what a full backup archives besides the config and
// certificates: the web root, the domains.d directory and each domain's root.
func backupDomainPaths(cfg *config.Config, configPath string) (webRoot, domainsDir string, roots []string) {
	domainsDir = cfg.DomainsDir
	if domainsDir != "" && !filepath.IsAbs(domainsDir) {
		domainsDir = filepath.Join(filepath.Dir(configPath), domainsDir)
	}
	for _, d := range cfg.Domains {
		if d.Root != "" {
			roots = append(roots, d.Root)
		}
	}
	return cfg.Global.WebRoot, domainsDir, roots
}

func (s *Server) SetConfigPath(path string) {
	s.configPath = path

	// Persist blocked unknown domains alongside config
	blockedPath := filepath.Join(filepath.Dir(path), "blocked-hosts.txt")
	s.unknownHosts.SetPersistPath(blockedPath)
	if err := s.previews.SetPath(filepath.Join(filepath.Dir(path), "previews.json")); err != nil {
		s.logger.Error("website preview links not loaded", "error", err)
	} else {
		// A domain removed from the config while UWAS was stopped keeps no
		// links (F72203).
		s.cfgMu().RLock()
		domains := append([]config.Domain(nil), s.config.Domains...)
		s.cfgMu().RUnlock()
		s.dropRemovedDomainPreviews(domains)
	}

	if err := s.bwMgr.SetPath(filepath.Join(filepath.Dir(path), "bandwidth.json")); err != nil {
		s.logger.Error("stored bandwidth usage not loaded", "error", err)
	}

	if s.admin != nil {
		s.admin.SetConfigPath(path)
	}
	if s.backupMgr != nil {
		certsDir := s.config.Global.ACME.Storage
		s.backupMgr.SetPaths(path, certsDir)

		// Set domain content paths for full backup (web files + databases)
		webRoot, domainsDir, roots := backupDomainPaths(s.config, path)
		s.backupMgr.SetDomainPaths(webRoot, domainsDir, roots)

		// Wire Docker DB dump into backup
		backup.SetDockerDumpFunc(func() (map[string]backup.DockerDump, error) {
			containers, err := database.ListDockerDBs()
			if err != nil {
				// No docker binary is the host without containers; a daemon
				// that could not be asked may hold databases (F64600).
				if errors.Is(err, exec.ErrNotFound) {
					return nil, nil
				}
				return nil, err
			}
			dumps := make(map[string]backup.DockerDump)
			var failed []error
			for _, c := range containers {
				// A stopped container cannot be dumped. Skipped silently, the
				// backup counted as complete and retention pruned the older
				// one still holding its databases (F68401, as F64600).
				if !c.Running {
					s.logger.Warn("backup: docker DB container not running, its databases are not in this backup", "container", c.Name)
					failed = append(failed, fmt.Errorf("%s: container not running", c.Name))
					continue
				}
				shortName := strings.TrimPrefix(c.Name, "uwas-db-")
				dumps[shortName] = func(w io.Writer) error {
					return database.DockerDBExportTo(shortName, "--all-databases", w)
				}
			}
			return dumps, errors.Join(failed...)
		})
	}
}

// alertChannels turns the alerting block into the channels notify knows how
// to deliver to. Only fully-configured ones are enabled: half a Telegram
// setup should stay silent rather than fail on every alert.
//
// smtp_host carries host:port, which is how the panel asks for it and what
// notify's email sender expects to split.
func alertChannels(cfg config.AlertingConfig) []notify.Channel {
	var out []notify.Channel
	if cfg.SlackURL != "" {
		out = append(out, notify.Channel{
			Type: "slack", Enabled: true,
			Config: map[string]string{"webhook_url": cfg.SlackURL},
		})
	}
	if cfg.TelegramToken != "" && cfg.TelegramChatID != "" {
		out = append(out, notify.Channel{
			Type: "telegram", Enabled: true,
			Config: map[string]string{"bot_token": cfg.TelegramToken, "chat_id": cfg.TelegramChatID},
		})
	}
	if cfg.EmailSMTP != "" && cfg.EmailTo != "" {
		host, port, err := net.SplitHostPort(cfg.EmailSMTP)
		if err != nil {
			host, port = cfg.EmailSMTP, "587"
		}
		conf := map[string]string{
			"smtp_host": host, "smtp_port": port,
			"from": cfg.EmailFrom, "to": cfg.EmailTo,
		}
		if cfg.EmailUser != "" {
			conf["smtp_user"], conf["smtp_pass"] = cfg.EmailUser, cfg.EmailPassword
		}
		out = append(out, notify.Channel{Type: "email", Enabled: true, Config: conf})
	}
	return out
}

func (s *Server) buildMiddlewareChain() http.Handler {
	if s.realIPTrust == nil {
		s.realIPTrust = middleware.NewRealIPTrust(s.realIPTrustedProxies())
	}
	mws := []middleware.Middleware{
		s.requestPathGate,
		middleware.Recovery(s.logger),
		middleware.RequestID(),
		middleware.RealIPDynamic(s.realIPTrust),
		s.blockedClientGate,
		middleware.SecurityHeaders(),
		middleware.CompressWith(1024, s.compressionPolicyFor),
	}

	// Global rate limiting (fallback for unknown domains and admin API). It is
	// swappable so a reload applies a changed or newly enabled limit (F1991).
	s.globalRL = &globalRateLimit{ctx: s.ctx, stats: s.securityStats}
	s.globalRL.set(s.config.Global.RateLimit.Requests, s.config.Global.RateLimit.Window.Duration)
	mws = append(mws, s.globalRL.middleware)

	// Security guard (built-in blocked paths only; each domain's own
	// security.blocked_paths is enforced per request in handleRequest, F2140)
	// + bot guard
	mws = append(mws, middleware.SecurityGuard(s.logger, nil, s.securityStats, s.answeredByBackend))
	mws = append(mws, middleware.BotGuard(s.logger, s.securityStats, s.blockEmptyUA.Load))

	mws = append(mws, middleware.AccessLog(s.logger, s.requestLog.Load))

	chain := middleware.Chain(mws...)
	return chain(http.HandlerFunc(s.handleRequest))
}

// maxRequestPath is the longest URL path served; a longer one is answered 414
// before anything runs on it. Apache (LimitRequestLine) and nginx
// (large_client_header_buffers) stop at about 8 KB. The limit on headers was
// 1 MB, so a path could be a hundred times longer than any real URL, and every
// per-request pass over it (the .htaccess directory walk, a location or cache
// rule regex) costs in proportion to its length (F14400, F14401).
const maxRequestPath = 8192

// requestPathGate answers 414 for a URL path longer than maxRequestPath. It
// runs before the access log, so it counts and logs the request itself: a flood
// of over-long URLs must not be invisible (F14702).
func (s *Server) requestPathGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.URL.Path) > maxRequestPath {
			s.metrics.RecordRequest(http.StatusRequestURITooLong)
			s.logLongRequestPath(r)
			w.Header().Set("Connection", "close")
			http.Error(w, "414 Request-URI Too Long", http.StatusRequestURITooLong)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// logLongRequestPath logs a refused over-long path, at most once a second. The
// line carries the start of the path, never the whole of it, and the number of
// requests held back since the last line.
func (s *Server) logLongRequestPath(r *http.Request) {
	now := time.Now().UnixNano()
	last := s.longPathLogAt.Load()
	if now-last < int64(time.Second) || !s.longPathLogAt.CompareAndSwap(last, now) {
		s.longPathSuppressed.Add(1)
		return
	}
	clip := func(v string, n int) string {
		if len(v) > n {
			return v[:n]
		}
		return v
	}
	s.logger.Warn("request path too long",
		"status", http.StatusRequestURITooLong,
		"remote", r.RemoteAddr,
		"method", r.Method,
		"host", clip(r.Host, 253),
		"path_len", len(r.URL.Path),
		"path", clip(r.URL.Path, 120),
		"suppressed", s.longPathSuppressed.Swap(0))
}

// blockedClientGate refuses a request whose resolved client address is banned
// by the autoblocker. The listener guard only sees the TCP peer, so a ban never
// applied to HTTP/3 (UDP, no guarded listener), to PROXY-protocol listeners
// (guard skipped) or to a client behind a trusted proxy or CDN (the peer is the
// whitelisted edge; the banned address is the forwarded one). It sits after
// RealIP so r.RemoteAddr is the client, and before everything that counts or
// logs the request (F2650).
func (s *Server) blockedClientGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ab := s.autoblocker; ab.Enabled() && ab.BlockedAddr(r.RemoteAddr) {
			w.Header().Set("Connection", "close")
			http.Error(w, "403 Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) realIPTrustedProxies() []string {
	if s == nil || s.config == nil {
		return nil
	}
	return realIPTrustedFrom(s.config)
}

// realIPTrustedFrom lists the proxies whose forwarded client address is
// believed: the operator's trusted_proxies plus the Cloudflare edge ranges.
func realIPTrustedFrom(cfg *config.Config) []string {
	trusted := append([]string(nil), cfg.Global.TrustedProxies...)
	return append(trusted, cfg.Global.Cloudflare.IPRanges...)
}

// firewallRollbackFile keeps a firewall enable that still awaits the operator's
// confirmation. Overridden in tests.
var firewallRollbackFile = "/var/lib/uwas/firewall-rollback"

// Start starts all listeners and blocks until shutdown.
func (s *Server) Start() error {
	workers := runtime.NumCPU()
	if s.config.Global.WorkerCount != "auto" {
		if n, err := strconv.Atoi(s.config.Global.WorkerCount); err == nil && n > 0 {
			workers = n
		} else {
			s.logger.Warn("invalid worker_count, falling back to NumCPU",
				"value", s.config.Global.WorkerCount,
				"fallback", workers,
			)
		}
	}
	runtime.GOMAXPROCS(workers)

	// Before anything that can fail or take long: the operator may be locked
	// out until this runs (F73590).
	if found, left := firewall.ResumeRollback(firewallRollbackFile); found {
		s.logger.Warn("firewall was enabled but never confirmed; it is disabled unless confirmed in time",
			"seconds_left", int(left.Seconds()))
	}

	// Apply sane timeout defaults to prevent resource exhaustion
	s.applyTimeoutDefaults()

	// The PID file is written once the listeners are up (below): an instance
	// that fails to bind must not overwrite the running one's PID (F56301).

	// Start every registered app from /etc/uwas/apps.d/, then re-resolve
	// the proxy pools that reference them. A slow app does not hold this up
	// for long (F73501).
	s.startRegisteredApps()
	s.detectUnusedPHP()

	s.tlsMgr.AllowSelfSigned = true
	s.tlsMgr.LoadExistingCerts()
	s.tlsMgr.LoadManualCerts()

	// ssl.client_ca / ssl.client_auth were never read at runtime; nothing
	// called into the TLS manager to parse them.
	if err := s.tlsMgr.LoadClientCAs(); err != nil {
		s.logger.Error("some client CAs could not be loaded", "error", err)
	}

	// Start HTTPS if any domain has SSL or HTTPS listen is explicitly configured.
	hasSSL := false
	for _, d := range s.config.Domains {
		if d.SSL.Mode == "auto" || d.SSL.Mode == "manual" {
			hasSSL = true
			break
		}
	}

	s.logger.Info("starting UWAS",
		"version", build.Version,
		"http", s.config.Global.HTTPListen,
		"https", s.config.Global.HTTPSListen,
		"workers", workers,
		"domains", len(s.config.Domains),
		"tls", hasSSL,
		"cache", s.cache != nil,
	)

	// Signal handling
	s.wg.Add(1)
	go s.handleSignals()

	// joinOnErr makes an early startup failure join the signal-handler
	// goroutine instead of leaking it. handleSignals exits only when ctx is
	// cancelled or a signal arrives, so cancelling here is the same nudge the
	// normal shutdown path relies on; the normal path joins it at the wg.Wait
	// below, and only these early returns needed the extra step. (A startHTTP3
	// failure is deliberately not routed here: it only logs a warning.)
	joinOnErr := func(err error) error {
		if err != nil {
			s.cancel()
			// A listener that already started is in s.wg too, and its Serve
			// only returns once the server is closed — cancelling ctx does not
			// reach it. Without this an HTTPS bind failure after HTTP came up
			// left Start parked in Wait forever, with port 80 still serving.
			if s.httpSrv != nil {
				s.httpSrv.Close()
			}
			if s.httpsSrv != nil {
				s.httpsSrv.Close()
			}
			s.wg.Wait()
			// The apps were launched above, before any listener. They run in
			// their own process group, so without this they outlive the failed
			// start and keep their ports (F57000).
			if s.appsMgr != nil {
				s.stopApps()
			}
		}
		return err
	}

	// Evict idle per-location rate-limit entries to bound memory.
	s.logger.SafeGo("ratelimit.janitor", func() { s.locationLimiterJanitor(s.ctx) })

	// HTTP listener
	if err := s.startHTTP(); err != nil {
		return joinOnErr(err)
	}

	// HTTPS listener
	if hasSSL {
		if err := s.startHTTPS(); err != nil {
			return joinOnErr(err)
		}
		s.logger.SafeGo("tls.obtain", func() { s.tlsMgr.ObtainCerts(s.ctx) })
		s.startRenewal()

		// HTTP/3 (QUIC) listener on same port
		s.startHTTP3IfEnabled()
	}

	if err := s.writePID(); err != nil {
		s.logger.Warn("failed to write pid file", "error", err)
	}

	// Uptime monitor
	if s.monitor != nil {
		s.logger.SafeGo("monitor", func() { s.monitor.Start(s.ctx) })
	}

	// Autoblock expiry, firewall sync and state persistence
	if s.autoblocker.Enabled() {
		// Joined by Start's wg.Wait after shutdown, so the final state save
		// finishes before the process exits (F2261).
		s.wg.Add(1)
		s.logger.SafeGo("autoblock", func() {
			defer s.wg.Done()
			s.autoblocker.Start(s.ctx)
		})
	}

	// Bandwidth counters; shutdown saves them a last time.
	s.logger.SafeGo("bandwidth.save", func() {
		s.bwMgr.SaveEvery(s.ctx, time.Minute, func(err error) {
			s.logger.Error("bandwidth usage not saved", "error", err)
		})
	})

	// Backup scheduler
	if s.backupMgr != nil {
		if cron := s.config.Global.Backup.Cron; cron != "" {
			s.backupMgr.ScheduleBackupCron(cron)
			s.logger.Info("backup scheduler started", "cron", cron)
		} else if sched := s.config.Global.Backup.Schedule; sched != "" {
			if d, err := time.ParseDuration(sched); err == nil && d > 0 {
				s.backupMgr.ScheduleBackup(d)
				s.logger.Info("backup scheduler started", "interval", d)
			}
		}
	}

	// Built-in SFTP server
	if s.config.Global.SFTPListen != "" {
		apiKey := s.config.Global.Admin.APIKey
		if strings.TrimSpace(apiKey) == "" {
			s.logger.Error("refusing SFTP start: admin api_key is empty (SFTP passwords are derived from it)")
		} else if config.IsWeakAdminKey(apiKey) {
			s.logger.Error("refusing SFTP start: admin api_key is a well-known placeholder (SFTP passwords are derived from it, so anyone could compute them)")
		} else {
			s.sftpMu.Lock()
			users := s.sftpUsersLocked(s.config.Domains, apiKey)
			s.sftpSrv = sftpserver.New(sftpserver.Config{
				Listen: s.config.Global.SFTPListen,
				Users:  users,
			}, s.logger)
			s.sftpMu.Unlock()
			if err := s.sftpSrv.Start(); err != nil {
				s.logger.Warn("SFTP server start failed", "error", err)
			}
		}
	}

	// Protect admin port from firewall deny
	firewall.SetAdminPort(s.config.Global.Admin.Listen)

	// Admin API
	if s.admin != nil {
		go func() {
			if err := s.admin.Start(); err != nil && err != http.ErrServerClosed {
				s.logger.Error("admin API error", "error", err)
			}
		}()
	}

	// Start log rotation cleanup
	s.domainLogs.StartCleanup()

	// Liveness watchdog. READY=1 goes out unconditionally so a systemd unit
	// that waits for notification starts cleanly whether or not probing is on.
	//
	// The admin server is already accepting requests by this point, so config
	// writers can run concurrently with this read. Copy only GlobalConfig, and
	// under the lock reload takes: the watchdog needs the listener addresses
	// and its own settings, none of which live in Config.Domains — and Domains
	// is the field the admin domain-CRUD path mutates (under a *separate*
	// mutex). Copying the whole *s.config would read that slice header and race
	// a concurrent domain add; copying Global alone touches nothing a domain
	// write does.
	s.cfgMu().RLock()
	dogGlobal := s.config.Global
	s.cfgMu().RUnlock()
	s.dog = newWatchdog(&config.Config{Global: dogGlobal}, s.logger)
	s.dog.NotifyReady()
	if dogGlobal.Watchdog.Enabled {
		s.logger.SafeGo("watchdog", func() { s.dog.Run(s.ctx) })
	}

	<-s.ctx.Done()
	s.shutdown()
	s.wg.Wait()
	s.removePID()
	s.logger.Info("UWAS stopped")
	return nil
}

func (s *Server) startHTTP() error {
	addr := s.config.Global.HTTPListen

	s.httpSrv = &http.Server{
		Handler:           writeProgress(http.HandlerFunc(s.handleHTTP), s.config.Global.Timeouts.Write.Duration),
		ReadTimeout:       s.config.Global.Timeouts.Read.Duration,
		ReadHeaderTimeout: s.config.Global.Timeouts.ReadHeader.Duration,
		WriteTimeout:      s.config.Global.Timeouts.Write.Duration,
		IdleTimeout:       s.config.Global.Timeouts.Idle.Duration,
		MaxHeaderBytes:    s.config.Global.Timeouts.MaxHeaderBytes,
		ErrorLog:          s.logger.StdLogger(),
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	ln = s.guardListener(ln)

	s.logger.Info("listening", "address", addr, "protocol", "HTTP")

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if err := s.httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			s.logger.Error("http serve error", "error", err)
		}
	}()

	return nil
}

// startTLSFor brings up what the first SSL domain needs when it arrives after
// startup: the HTTPS listener and the certificate renewal loop.
func (s *Server) startTLSFor(domains []config.Domain) {
	for _, d := range domains {
		if d.SSL.Mode != "auto" && d.SSL.Mode != "manual" {
			continue
		}
		if !s.hasHTTPS() {
			s.logger.Info("SSL domain added — starting HTTPS listener")
			if err := s.startHTTPS(); err != nil {
				s.logger.Error("failed to start HTTPS", "error", err)
			} else {
				s.startHTTP3IfEnabled()
			}
		}
		s.startRenewal()
		return
	}
}

// startHTTP3IfEnabled follows every start of the HTTPS listener. Only Start used
// to do it, so a server that got its first SSL domain while running served no
// HTTP/3 until it was restarted (F72982).
func (s *Server) startHTTP3IfEnabled() {
	s.cfgMu().RLock()
	enabled := s.config.Global.HTTP3Enabled
	s.cfgMu().RUnlock()
	if !enabled {
		return
	}
	if err := s.startHTTP3(); err != nil {
		s.logger.Warn("http/3 start failed", "error", err)
	}
}

// startRenewal starts the certificate renewal loop unless it already runs. Only
// Start used to do it, so certificates of a server that booted without an SSL
// domain were never renewed (F72933).
func (s *Server) startRenewal() {
	s.renewalOnce.Do(func() { s.tlsMgr.StartRenewal(s.ctx) })
}

func (s *Server) hasHTTPS() bool {
	s.httpsMu.Lock()
	defer s.httpsMu.Unlock()
	return s.httpsSrv != nil
}

func (s *Server) startHTTPS() error {
	s.httpsMu.Lock()
	defer s.httpsMu.Unlock()
	if s.httpsSrv != nil {
		return nil
	}

	s.cfgMu().RLock()
	addr := s.config.Global.HTTPSListen
	timeouts := s.config.Global.Timeouts
	proxyProtocol := s.config.Global.ProxyProtocol
	s.cfgMu().RUnlock()

	tlsCfg := s.tlsMgr.TLSConfig()

	tcpLn, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	srv := &http.Server{
		Handler:           writeProgress(s.configuredHostsOnly(s.handler), timeouts.Write.Duration),
		TLSConfig:         tlsCfg,
		ReadTimeout:       timeouts.Read.Duration,
		ReadHeaderTimeout: timeouts.ReadHeader.Duration,
		WriteTimeout:      timeouts.Write.Duration,
		IdleTimeout:       timeouts.Idle.Duration,
		MaxHeaderBytes:    timeouts.MaxHeaderBytes,
		ErrorLog:          s.logger.StdLogger(),
	}
	s.httpsSrv = srv

	// Guard first, so a blocked source is dropped before the PROXY header is
	// read and long before the TLS handshake starts.
	var ln net.Listener = s.guardListener(tcpLn)

	// Wrap with PROXY protocol if enabled (HAProxy, Cloudflare, etc.)
	if proxyProtocol {
		ln = newProxyProtoListener(ln)
	}
	ln = tls.NewListener(ln, tlsCfg)

	s.logger.Info("listening", "address", addr, "protocol", "HTTPS")

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			s.logger.Error("https serve error", "error", err)
		}
	}()

	return nil
}

// rejectUnknownHost answers a Host that matches no configured domain: it is
// recorded as unknown and refused, or refused outright once blocked.
func (s *Server) rejectUnknownHost(w http.ResponseWriter, r *http.Request) {
	if s.unknownHosts.Record(r.Host) {
		w.Header().Set("Connection", "close")
		http.Error(w, "403 Forbidden", http.StatusForbidden)
		return
	}
	renderErrorPage(w, 421)
}

// configuredHostsOnly puts the plain-HTTP listener's unknown-host rule in
// front of the TLS entry handlers. The router answers an unknown Host with its
// fallback domain (the first configured one), so without this gate a client
// with a valid SNI read that tenant's site under any Host and the unknown-host
// tracker never saw it (F2561).
func (s *Server) configuredHostsOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, configured := s.vhosts.LookupWithStatus(r.Host); !configured {
			s.rejectUnknownHost(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleHTTP handles port 80: ACME challenges, HTTPS redirect, or serve non-SSL domains.
// Unknown/blocked domains are rejected immediately — they never touch the middleware chain.
// Wrapped in recovery to prevent panics from crashing the connection handler.
func (s *Server) handleHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			// http.ErrAbortHandler is a deliberate abort (middleware.Recovery
			// raises it for a response that already started, a proxy raises it
			// for a broken body). Answering it with an error page would append
			// text to a half-sent body and end it as if complete (F9000).
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			s.logger.Error("panic recovered in handleHTTP", "error", rec, "path", strings.ReplaceAll(r.URL.Path, "\n", "\\n"))
			http.Error(w, "500 Internal Server Error", http.StatusInternalServerError)
		}
	}()

	// ACME challenges must pass through (for cert issuance).
	if s.tlsMgr.HandleHTTPChallenge(w, r) {
		return
	}

	// Website preview links (#124) are not configured hosts; they are served
	// for their domain here, on plain HTTP only (no certificate for the name).
	if s.servePreviewHost(w, r) {
		return
	}

	// Unknown domains: track + reject if host is not a configured domain.
	// Fallback domain exists for serving configured domains, not for tracking unknown ones.
	domain, configured := s.vhosts.LookupWithStatus(r.Host)
	if !configured {
		s.rejectUnknownHost(w, r)
		return
	}
	if s.rejectNonCloudflareOrigin(w, r, domain) {
		return
	}
	// Only redirect to HTTPS automatically when a usable certificate is loaded.
	// For auto-SSL domains whose ACME issuance is still pending (new domain,
	// DNS not yet pointed, rate-limited, etc.), redirecting blindly produces
	// an unrecoverable TLS handshake error. Falling through to plain HTTP
	// keeps the site reachable until the cert is obtained, after which the
	// redirect path kicks in automatically on the next request. Force SSL is
	// the operator's explicit override for domains that must always redirect.
	sslEnabled := domain.SSL.Mode == "auto" || domain.SSL.Mode == "manual"
	// The redirect goes to domain.Host, so the cert check asks about that name
	// too: r.Host is raw client text (port, trailing dot, the router's derived
	// www or apex variant) and on its own is not a cert-store key (F2560). The
	// normalised request host stays in the check for per-host certs under a
	// wildcard domain.
	if sslEnabled && (domain.SSL.ForceSSL || s.tlsMgr.HasCert(domain.Host) || s.tlsMgr.HasCert(cache.NormalizeHost(r.Host))) {
		// Redirect straight to the canonical host so http://apex does not take
		// two hops (→ https://apex → https://www) when www is primary.
		// Use domain.Host (operator-configured) rather than r.Host (client-supplied)
		// to prevent an attacker redirecting victims to an arbitrary domain via
		// a crafted Host header on a server that hosts multiple domains.
		targetHost := domain.Host
		if strings.HasPrefix(targetHost, "*.") {
			// A wildcard domain has no single configured host: its host is
			// the pattern, and "https://*.example.com/" is not a URL anyone
			// can follow (F47600). The request host is inside the domain's
			// suffix (the wildcard match above proved it), so it is the one
			// name that cannot aim the redirect elsewhere.
			targetHost = config.CanonicalHost(cache.NormalizeHost(r.Host))
		} else if ch, ok := canonicalHostname(domain, domain.Host); ok {
			targetHost = ch
		}
		target := "https://" + targetHost + r.URL.RequestURI()
		w.Header().Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}

	// Non-SSL configured domain, or SSL configured but cert not yet loaded —
	// serve over plain HTTP so the upstream/static handler can respond.
	s.handler.ServeHTTP(w, r)
}

func (s *Server) rejectNonCloudflareOrigin(w http.ResponseWriter, r *http.Request, domain *config.Domain) bool {
	if domain == nil || !domain.Security.CloudflareOnly {
		return false
	}
	// Snapshot the Cloudflare ranges under configMu — reload() overwrites the
	// whole *s.config struct under the write lock, so reading the slice header
	// here without the read lock is a data race.
	s.cfgMu().RLock()
	cfRanges := s.config.Global.Cloudflare.IPRanges
	s.cfgMu().RUnlock()
	originIP := directPeerIP(r)
	allowed := originIP != "" && s.cloudflareIPs.Contains(originIP, cfRanges)
	if allowed {
		return false
	}
	clientIP := r.RemoteAddr
	if host, _, err := net.SplitHostPort(clientIP); err == nil {
		clientIP = host
	}
	reason := "cloudflare_only"
	if len(cfRanges) == 0 {
		reason = "cloudflare_only_no_ranges"
	}
	// Both sinks below record this request. Compute the redacted URI once so
	// they cannot disagree: the dashboard entry is the same sensitive-param
	// redaction as the log line, not a raw RequestURI.
	safeURI := middleware.SanitizeURI(r)
	if s.securityStats != nil {
		s.securityStats.Record(clientIP, safeURI, reason, r.UserAgent())
	}
	s.logger.Warn("blocked non-Cloudflare origin request",
		"host", r.Host,
		"domain", domain.Host,
		"origin_ip", originIP,
		"client_ip", clientIP,
		"path", safeURI,
		"user_agent", r.UserAgent(),
	)
	w.Header().Set("Connection", "close")
	renderErrorPage(w, 421)
	return true
}

func directPeerIP(r *http.Request) string {
	if ip := strings.TrimSpace(middleware.DirectIP(r)); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (s *Server) handleSignals() {
	defer s.wg.Done()

	// SIGINT/SIGTERM and SIGHUP use separate channels: the first shutdown
	// signal must hand SIGINT/SIGTERM back to the default action, so a second
	// Ctrl+C during the drain forces the process down, while a SIGHUP during
	// the drain stays harmless.
	termCh := make(chan os.Signal, 1)
	signal.Notify(termCh, syscall.SIGINT, syscall.SIGTERM)
	hupCh := make(chan os.Signal, 1)
	signal.Notify(hupCh, syscall.SIGHUP)

	for {
		select {
		case <-hupCh:
			s.logger.Info("received SIGHUP, reloading config")
			if err := s.reload(); err != nil {
				s.logger.Error("config reload failed", "error", err)
			}
		case sig := <-termCh:
			s.logger.Info("received signal, shutting down", "signal", sig)
			signal.Stop(termCh)
			s.cancel()
			return
		case <-s.ctx.Done():
			signal.Stop(termCh)
			return
		}
	}
}

func (s *Server) shutdown() {
	grace := s.config.Global.Timeouts.ShutdownGrace.Duration
	s.logger.Info("shutting down gracefully...", "grace_period", grace)

	// Tell systemd this exit is intentional before the listeners go away, so
	// the shutdown is not read as the watchdog firing.
	s.dog.NotifyStopping()

	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()

	// Drain in-flight requests on HTTP and HTTPS listeners.
	if s.httpSrv != nil {
		if err := s.httpSrv.Shutdown(ctx); err != nil {
			s.logger.Warn("http shutdown error", "error", err)
		}
	}
	s.httpsMu.Lock()
	httpsSrv := s.httpsSrv
	s.httpsMu.Unlock()
	if httpsSrv != nil {
		if err := httpsSrv.Shutdown(ctx); err != nil {
			s.logger.Warn("https shutdown error", "error", err)
		}
	}

	// HTTP/3 (QUIC) graceful shutdown: quic-go http3.Server doesn't have a
	// Shutdown() method, so we close it immediately. This is acceptable since
	// QUIC connections are established quickly and browsers retry on TCP.
	s.cfgMu().RLock()
	h3srv := s.h3srv
	s.cfgMu().RUnlock()
	if h3srv != nil {
		h3srv.Close()
	}

	// Before the apps and PHP are stopped, which can take long enough for
	// systemd to end the process.
	if s.bwMgr != nil {
		if err := s.bwMgr.Save(); err != nil {
			s.logger.Error("bandwidth usage not saved", "error", err)
		}
	}

	// Gracefully shut down the admin API server.
	if s.admin != nil {
		if srv := s.admin.HTTPServer(); srv != nil {
			if err := srv.Shutdown(ctx); err != nil {
				s.logger.Warn("admin shutdown error", "error", err)
			}
		}
		s.admin.Close()
	}

	// Stop all standalone app processes (Node.js, Python, Docker, etc.)
	if s.appsMgr != nil {
		s.stopApps()
		s.logger.Info("all app processes stopped")
	}

	// Stop all PHP processes.
	if s.phpMgr != nil {
		for _, inst := range s.phpMgr.GetDomainInstances() {
			if inst.Running {
				if err := s.phpMgr.StopDomain(inst.Domain); err != nil {
					s.logger.Warn("failed to stop PHP", "domain", inst.Domain, "error", err)
				}
			}
		}
		// The per-version workers started from the dashboard (StartFPM) run in
		// their own process group, so outside a cgroup kill they outlived UWAS,
		// untracked, still holding their listen address (F66300).
		s.phpMgr.StopAll()
		s.logger.Info("all PHP processes stopped")
	}

	// Close per-domain log files.
	if s.domainLogs != nil {
		s.domainLogs.Close()
	}

	// Stop webhook manager.
	if s.webhookMgr != nil {
		s.webhookMgr.Close()
	}

	// Stop the backup scheduler if running.
	if s.backupMgr != nil {
		s.backupMgr.Stop()
	}

	// Stop built-in SFTP server.
	if s.sftpSrv != nil {
		s.sftpSrv.Shutdown()
	}

	s.logger.Info("shutdown complete")
}

// autoAssignPHP assigns PHP to all PHP-type domains on server startup.
// Uses system php-fpm socket if available (shared), otherwise starts per-domain processes.
// FetchFragment makes an internal sub-request for an ESI fragment.
// Implements cache.ESIFragmentFetcher.
func (s *Server) FetchFragment(host, path string, parentReq *http.Request) ([]byte, int, http.Header, error) {
	// The sub-request is served by handleRequest, not dispatchHandler: a
	// fragment path must meet the same blocked_paths, location basic_auth,
	// .htaccess and rewrite rules as a client asking for it, or an ESI include
	// reads what the client could not (F4501). It carries the parent's
	// identity (address, credentials) so those rules decide as they would for
	// the parent's client.
	reqCtx := context.WithValue(parentReq.Context(), esiSubrequestKey{}, true)
	// The src comes from the fragment body, where the ESI matcher src="([^"]+)"
	// happily captures a literal newline; url.Parse rejects control characters.
	// Handling the error keeps a malformed template an error instead of a nil
	// dereference on the next line.
	req, err := http.NewRequestWithContext(reqCtx, "GET", path, nil)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("ESI: build sub-request for %q: %w", path, err)
	}
	req.Host = host
	req.URL.Path = fragmentURLPath(path)
	req.RemoteAddr = parentReq.RemoteAddr
	req.Header.Set("Accept", "text/html, */*")
	req.Header.Set("Cookie", parentReq.Header.Get("Cookie"))
	for _, h := range []string{"Authorization", "User-Agent", "Referer", "X-Forwarded-For", "X-Real-IP"} {
		if v := parentReq.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	req.Header.Set("X-ESI-Subrequest", "true")

	domain := s.vhosts.Lookup(host)
	if domain == nil {
		return nil, 0, nil, fmt.Errorf("ESI: domain not found: %s", host)
	}
	if domain.Type == "redirect" {
		return nil, 0, nil, fmt.Errorf("ESI: unsupported type: %s", domain.Type)
	}

	rec := &fragmentRecorder{ResponseRecorder: httptest.NewRecorder(), limit: cache.ESIMaxOutputBytes}
	s.handleRequest(rec, req)
	if rec.over {
		return nil, 0, nil, fmt.Errorf("ESI: fragment %s is larger than %d bytes", path, cache.ESIMaxOutputBytes)
	}

	result := rec.Result()
	keepLateNoStore(result.Header, rec.Header())
	body, readErr := io.ReadAll(result.Body)
	result.Body.Close()
	if readErr != nil {
		return nil, 0, nil, fmt.Errorf("ESI: read body: %w", readErr)
	}
	// A fragment fetched with the parent's credentials may be for that user
	// only; the fragment cache is not credential-aware, so keep it out of it.
	if parentReq.Header.Get("Authorization") != "" {
		result.Header.Set("Cache-Control", "private")
	}
	return body, result.StatusCode, result.Header, nil
}

// FragmentAllowed reports whether the .htaccess rules let the parent's client
// read the fragment at path, as the sub-request FetchFragment would make it. It
// guards the fragment cache, which would otherwise replay a copy filled while
// the rules allowed it (F17402).
func (s *Server) FragmentAllowed(host, path string, parentReq *http.Request) bool {
	domain := s.vhosts.Lookup(host)
	if domain == nil || domain.Root == "" {
		return true
	}
	req, err := http.NewRequestWithContext(parentReq.Context(), "GET", path, nil)
	if err != nil {
		return false
	}
	req.Host = host
	req.URL.Path = fragmentURLPath(path)
	req.RemoteAddr = parentReq.RemoteAddr
	for _, h := range []string{"User-Agent", "Referer", "X-Forwarded-For", "X-Real-IP"} {
		if v := parentReq.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	ctx := &router.RequestContext{Request: req}
	return s.htaccessAccessForURL(ctx, domain).status == 0
}

// fragmentURLPath is the path part of an ESI src. A src such as
// "/frag.php?id=1" was parsed into path and query by NewRequest, then the whole
// string was written back over URL.Path, so the router, the static handler and
// the .htaccess check looked for a file literally named "frag.php?id=1" (F21100).
func fragmentURLPath(src string) string {
	if i := strings.IndexAny(src, "?#"); i >= 0 {
		return src[:i]
	}
	return src
}

// esiSubrequestKey marks a request context as an internal ESI sub-request.
type esiSubrequestKey struct{}

// errFragmentTooLarge is what a fragmentRecorder returns for a write past its
// limit, so the handler producing the fragment stops instead of running on.
var errFragmentTooLarge = errors.New("ESI fragment too large")

// fragmentRecorder is the ResponseRecorder an ESI sub-request is served into,
// refusing bytes past limit. The page may take no more than ESIMaxOutputBytes
// of fragments in all, so a larger one is an error whatever it holds, and it was
// buffered twice (in the recorder, then by ReadAll) before that was looked at
// (F14701).
type fragmentRecorder struct {
	*httptest.ResponseRecorder
	limit int
	over  bool
}

func (f *fragmentRecorder) Write(b []byte) (int, error) {
	if f.Body.Len()+len(b) > f.limit {
		f.over = true
		return 0, errFragmentTooLarge
	}
	return f.ResponseRecorder.Write(b)
}

func (f *fragmentRecorder) WriteString(s string) (int, error) {
	if f.Body.Len()+len(s) > f.limit {
		f.over = true
		return 0, errFragmentTooLarge
	}
	return f.ResponseRecorder.WriteString(s)
}

func (s *Server) autoAssignPHP(phpMgr *phpmanager.Manager, cfg *config.Config) {
	status := phpMgr.Status()
	if len(status) == 0 {
		// Sites whose PHP runs on another host or in a container need none here.
		if !slices.ContainsFunc(cfg.Domains, func(d config.Domain) bool { return d.Type == "php" && !isOtherHostAddr(d.PHP.FPMAddress) }) {
			return
		}
		s.logger.Warn("no PHP-CGI/FPM detected — PHP sites will not work")
		return
	}

	defaultVer := status[0].Version

	// Assign all PHP-type domains.
	for _, d := range cfg.Domains {
		if d.Type != "php" {
			continue
		}

		dedicated := d.PHP.Pool == config.PHPPoolDedicated
		phpMgr.SetDomainPool(d.Host, dedicated)

		// If domain already has a working FPM address (from config file), register it.
		// A dedicated-pool domain always gets its own worker: at startup
		// nothing UWAS started is running yet, so a reachable address is a
		// shared pool's (#127).
		// PHP on another host or in a container was not put there by UWAS, and
		// after a reboot it may come up later than UWAS does. The site moved to
		// this server's own PHP, and stayed on it until UWAS was restarted.
		otherVersion := isOtherPHPVersion(phpMgr, d.PHP)
		otherHost := isOtherHostAddr(d.PHP.FPMAddress)
		reachable := !dedicated && d.PHP.FPMAddress != "" && !otherVersion && isAddrReachable(d.PHP.FPMAddress)
		if !dedicated && otherHost && !reachable {
			s.logger.Warn("configured PHP address does not answer yet; the site answers 502 until it does", "domain", d.Host, "address", d.PHP.FPMAddress)
		}
		if reachable || !dedicated && otherHost {
			// Register in phpMgr so it shows in PHP page domain list
			phpMgr.RegisterExistingDomain(d.Host, versionForFPMAddress(d.PHP.FPMAddress, status, defaultVer), d.PHP.FPMAddress, d.Root, d.PHP.ConfigOverrides)
			// The pool belongs to systemd, not to UWAS, so its workers cannot
			// be moved into a UWAS cgroup. Say so rather than leaving the
			// operator to believe domain.resources is in force.
			if hasResourceLimits(d.Resources) {
				s.logger.Warn("domain.resources cannot be enforced for a domain served by an external PHP-FPM pool",
					"domain", d.Host, "address", d.PHP.FPMAddress)
			}
			s.logger.Info("using configured PHP address", "domain", d.Host, "address", d.PHP.FPMAddress)
			continue
		}
		if otherVersion {
			s.logger.Warn("configured PHP address belongs to another PHP version, re-assigning", "domain", d.Host, "version", d.PHP.Version, "address", d.PHP.FPMAddress)
		} else if d.PHP.FPMAddress != "" {
			s.logger.Warn("configured PHP address unreachable, re-assigning", "domain", d.Host, "address", d.PHP.FPMAddress)
		}

		version, ok := configuredPHPVersion(d.PHP.Version, status, defaultVer)
		if !ok {
			s.logger.Error("the PHP version assigned to the site is not installed or is disabled; the site answers 503 until it is installed (and UWAS restarted) or another version is chosen in the panel",
				"domain", d.Host, "version", d.PHP.Version)
			if s.phpMissing == nil {
				s.phpMissing = make(map[missingPHP]bool)
			}
			s.phpMissing[missingPHP{d.PHP.Version, d.PHP.FPMAddress}] = true
			continue
		}
		inst, err := assignPHPForDomain(phpMgr, d, version, s.logger)
		if err != nil {
			continue // already assigned, or start failed (logged)
		}
		// Sync FPM address in config.
		for i := range cfg.Domains {
			if cfg.Domains[i].Host == d.Host {
				cfg.Domains[i].PHP.FPMAddress = inst.ListenAddr
				break
			}
		}
		s.logger.Info("PHP assigned to domain", "domain", d.Host, "version", version, "listen", inst.ListenAddr)
	}
}

// missingPHP is a php.version that is not installed, with the address its site
// had: where nothing or another version answers.
type missingPHP struct{ version, addr string }

// phpVersionMissing reports whether the site must not be handed to its PHP
// address, because its assigned version was not there at startup and it has
// been given no other since (F73807).
func (s *Server) phpVersionMissing(d *config.Domain) bool {
	if !s.phpMissing[missingPHP{d.PHP.Version, d.PHP.FPMAddress}] || s.phpMgr == nil {
		return false
	}
	return !slices.ContainsFunc(s.phpMgr.GetDomainInstances(), func(in phpmanager.DomainPHP) bool { return in.Domain == d.Host })
}

// isOtherPHPVersion reports whether the site's address is a socket of another
// PHP version than php.version. A socket named after its version is what the
// operator asked for, and wins.
func isOtherPHPVersion(mgr interface {
	SocketOfOtherVersion(addr, version string) bool
}, p config.PHPConfig) bool {
	return p.Version != "" && !fpmSocketVersionRE.MatchString(p.FPMAddress) && mgr.SocketOfOtherVersion(p.FPMAddress, p.Version)
}

// configuredPHPVersion returns the installed, enabled version that php.version
// names ("8.4" or "8.4.19"), or defaultVer when it is empty (F72101). Another
// patch release of the same branch will do: the stored number is the one at the
// time of assignment, and after an update of 8.2.20 to 8.2.21 the site moved to
// defaultVer (F73806). ok is false when the branch is not there.
func configuredPHPVersion(want string, status []phpmanager.PHPStatus, defaultVer string) (version string, ok bool) {
	if want == "" {
		return defaultVer, true
	}
	branch := want
	if parts := strings.SplitN(want, ".", 3); len(parts) == 3 {
		branch = parts[0] + "." + parts[1]
	}
	for _, prefix := range []string{want, branch} {
		for _, st := range status {
			if !st.Disabled && (st.Version == prefix || strings.HasPrefix(st.Version, prefix+".")) {
				return st.Version, true
			}
		}
	}
	return "", false
}

// fpmSocketVersionRE picks the branch out of a socket file name such as
// php8.4-fpm.sock or php8.4.sock.
var fpmSocketVersionRE = regexp.MustCompile(`php(\d+\.\d+)(?:-fpm)?\.sock$`)

// versionForFPMAddress returns the detected PHP version a domain's configured
// FPM address belongs to. The version is read from the socket file name
// (php8.4-fpm.sock -> the detected 8.4.x); a TCP address, a name without a
// version, or a branch that is not installed gets defaultVer. The domain was
// registered with the first detected version whatever its socket was, so the
// PHP page showed 8.6.0 next to php8.4-fpm.sock (#161).
func versionForFPMAddress(addr string, status []phpmanager.PHPStatus, defaultVer string) string {
	addr = strings.TrimPrefix(addr, "unix:")
	if !strings.HasPrefix(addr, "/") {
		return defaultVer
	}
	m := fpmSocketVersionRE.FindStringSubmatch(addr)
	if m == nil {
		return defaultVer
	}
	for _, st := range status {
		if st.Version == m[1] || strings.HasPrefix(st.Version, m[1]+".") {
			return st.Version
		}
	}
	return defaultVer
}

// buildDomainRateLimiters constructs the per-domain limiters.
//
// One function for both the startup and the reload path: they used to carry
// separate copies of this loop, which is how a limiter setting can be applied
// in one and forgotten in the other — and reappear on the first reload.
func buildDomainRateLimiters(ctx context.Context, domains []config.Domain, trustedProxies []string, log *logger.Logger) map[string]*middleware.RateLimiter {
	out := make(map[string]*middleware.RateLimiter)
	for _, d := range domains {
		if d.Security.RateLimit.Requests <= 0 {
			continue
		}
		window := d.Security.RateLimit.Window.Duration
		if window == 0 {
			window = time.Minute
		}
		rl := middleware.NewRateLimiter(ctx, d.Security.RateLimit.Requests, window)
		rl.SetTrustedProxies(trustedProxies)
		rl.SetKeyBy(d.Security.RateLimit.By)
		if !middleware.KnownRateLimitKey(d.Security.RateLimit.By) && log != nil {
			// Reported here rather than rejected at load: the field was
			// ignored until now, so a config carrying an odd value has been
			// running fine, and Load() failing would stop the server.
			log.Warn("unknown security.rate_limit.by; counting per client address",
				"domain", d.Host, "by", d.Security.RateLimit.By)
		}
		out[d.Host] = rl
	}
	return out
}

// phpAssigner is the slice of the PHP manager that autoAssignPHP needs. It
// exists so the wiring below can be tested: the real manager only reports PHP
// versions it detected on the host, which a test cannot supply.
type phpAssigner interface {
	AssignDomainWithRoot(domain, version, webRoot string) (*phpmanager.DomainPHP, error)
	SetDomainConfig(domain, key, value string) error
	SetDomainLimits(domain string, limits rlimit.Limits) bool
	StartDomain(domain string) error
}

// assignPHPForDomain assigns PHP to one domain and starts it.
//
// The web root, the domain's php.ini overrides and its resource limits must
// all be handed over before the process starts: buildDomainINI reads the
// first two when it writes the per-domain ini, and a cgroup has to exist
// before a process can be moved into it.
//
// This path used to call AssignDomain, which leaves the web root empty, and
// buildDomainINI gates upload_tmp_dir, session.save_path and sys_temp_dir on
// a non-empty web root. (open_basedir has a second source: fastcgi/env.go
// writes it per request.) A domain started at boot therefore kept the shared
// system temp directory for sessions and uploads, which the open_basedir list
// permits — so one domain could read another's session files. The same domain
// re-assigned through the admin panel got the isolation. The domain's
// ConfigOverrides were dropped here too, and its resource limits were never
// recorded at all.
func assignPHPForDomain(phpMgr phpAssigner, d config.Domain, version string, log *logger.Logger) (*phpmanager.DomainPHP, error) {
	inst, err := phpMgr.AssignDomainWithRoot(d.Host, version, d.Root)
	if err != nil {
		return nil, err
	}
	if d.Root == "" {
		log.Warn("PHP domain has no root; session and upload directories cannot be isolated",
			"domain", d.Host)
	}

	// SetDomainConfig validates each key, so a rejected override is reported
	// rather than silently dropped — and does not stop the others.
	for key, value := range d.PHP.ConfigOverrides {
		if err := phpMgr.SetDomainConfig(d.Host, key, value); err != nil {
			log.Warn("per-domain php.ini override rejected",
				"domain", d.Host, "key", key, "error", err)
		}
	}

	phpMgr.SetDomainLimits(d.Host, limitsFor(d.Resources))

	if err := phpMgr.StartDomain(d.Host); err != nil {
		log.Warn("PHP auto-start failed", "domain", d.Host, "error", err)
		return nil, err
	}
	return inst, nil
}

// limitsFor converts a domain's resource block into the rlimit form.
//
// domain.resources was dead configuration: internal/rlimit implemented cgroup
// v2 limits in full — Apply, AssignPID, Remove, with tests — and no package
// ever imported it. cpu_percent, memory_mb and pid_max were defaulted,
// merged, echoed back by the admin API, and never enforced.
func limitsFor(r config.ResourceLimits) rlimit.Limits {
	return rlimit.Limits{
		CPUPercent: r.CPUPercent,
		MemoryMB:   r.MemoryMB,
		PIDMax:     r.PIDMax,
	}
}

// applyPHPLimits pushes every PHP domain's resources block to the PHP manager.
// autoAssignPHP does it once, at startup; a reload or a panel edit that lowers
// memory_mb to contain a tenant used to change nothing until the worker
// happened to restart, because SetDomainLimits only records for the next start
// (F16301). A worker that runs outside any cgroup cannot be limited in place,
// so it is restarted.
func (s *Server) applyPHPLimits(domains []config.Domain) {
	if s.phpMgr == nil {
		return
	}
	for _, d := range domains {
		if d.Type != "php" {
			continue
		}
		// php.pool is read at the next assignment of the domain.
		s.phpMgr.SetDomainPool(d.Host, d.PHP.Pool == config.PHPPoolDedicated)
		changed, restart := s.phpMgr.UpdateDomainLimits(d.Host, limitsFor(d.Resources))
		if !changed || !restart {
			continue
		}
		if err := s.phpMgr.RestartDomain(d.Host); err != nil {
			s.logger.Warn("PHP restart for new resource limits failed; they apply at the next start",
				"domain", d.Host, "error", err)
		}
	}
}

// hasResourceLimits reports whether the operator asked for any limit.
func hasResourceLimits(r config.ResourceLimits) bool {
	return r.CPUPercent > 0 || r.MemoryMB > 0 || r.PIDMax > 0
}

// detectUnusedPHP finds the PHP of a server without a PHP site, which New does
// not look for. The panel said that no PHP is installed, and refused to add the
// first PHP site for that reason. In the background: no site waits for it.
func (s *Server) detectUnusedPHP() {
	if s.phpMgr == nil || configHasPHPDomains(s.config) {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if len(s.phpMgr.Installations()) == 0 {
			_ = s.phpMgr.Detect()
		}
	}()
}

func configHasPHPDomains(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	for _, d := range cfg.Domains {
		if d.Type == "php" {
			return true
		}
	}
	return false
}

// isOtherHostAddr reports whether a PHP address is TCP to another host than this
// one. The workers UWAS starts listen on 127.0.0.1. A name that does not resolve
// is none: "php:9000", taken over from a Docker setup, never answers here, and
// its site runs on this server's PHP.
func isOtherHostAddr(addr string) bool {
	if addr == "" || strings.HasPrefix(addr, "unix:") || strings.HasPrefix(addr, "/") {
		return false
	}
	host, _, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(addr, "tcp:"), "//"))
	if err != nil || host == "" || strings.EqualFold(host, "localhost") {
		return false
	}
	ips := []net.IP{net.ParseIP(host)}
	if ips[0] == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if ips, err = net.DefaultResolver.LookupIP(ctx, "ip", host); err != nil {
			return false
		}
	}
	return !slices.ContainsFunc(ips, func(ip net.IP) bool { return ip.IsLoopback() || ip.IsUnspecified() })
}

// isAddrReachable checks if an FPM address (tcp or unix socket) is reachable.
func isAddrReachable(addr string) bool {
	network := "tcp"
	dialAddr := addr
	switch {
	case strings.HasPrefix(addr, "unix:"):
		network = "unix"
		dialAddr = strings.TrimPrefix(addr[5:], "//")
	case strings.HasPrefix(addr, "/"):
		network = "unix"
	case strings.HasPrefix(addr, "tcp:"):
		// "tcp:php:9000", the form the FastCGI client and the shipped
		// configs use, was dialled with its prefix and always failed, so a
		// live pool so named counted as down and the domain was moved off it.
		// The documented "tcp://host:port" is the same address (F72936).
		dialAddr = strings.TrimPrefix(addr[4:], "//")
	}
	conn, err := net.DialTimeout(network, dialAddr, 2*time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// applyTimeoutDefaults sets sane timeout defaults to prevent resource exhaustion.
// These only apply when the user hasn't configured explicit values.
func (s *Server) applyTimeoutDefaults() {
	t := &s.config.Global.Timeouts
	if t.Read.Duration == 0 {
		t.Read.Duration = 30 * time.Second
	}
	if t.ReadHeader.Duration == 0 {
		t.ReadHeader.Duration = 10 * time.Second
	}
	if t.Write.Duration == 0 {
		t.Write.Duration = 120 * time.Second // PHP can be slow
	}
	if t.Idle.Duration == 0 {
		t.Idle.Duration = 120 * time.Second
	}
	if t.ShutdownGrace.Duration == 0 {
		t.ShutdownGrace.Duration = 15 * time.Second
	}
	if t.MaxHeaderBytes == 0 {
		t.MaxHeaderBytes = 1 << 20 // 1MB
	}
}

func (s *Server) writePID() error {
	pidFile := s.config.Global.PIDFile
	if pidFile == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(pidFile), 0755); err != nil {
		return err
	}
	return os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0644)
}

// removePID deletes the PID file only while it still names this process, so a
// server that lost a start race never removes the live instance's file.
func (s *Server) removePID() {
	pidFile := s.config.Global.PIDFile
	if pidFile == "" {
		return
	}
	data, err := os.ReadFile(pidFile)
	if err != nil || strings.TrimSpace(string(data)) != strconv.Itoa(os.Getpid()) {
		return
	}
	os.Remove(pidFile)
}

// matchPath and matchLocation delegate to internal/pathmatch, which owns the
// implementation. The admin API needs the same two matchers to tell an
// operator which rule will win for a given path, and it cannot import this
// package — the server constructs the admin server, so the dependency runs
// one way only. A second copy of the rules would answer differently from the
// request path sooner or later.
func matchPath(path, pattern string) bool { return pathmatch.Regex(path, pattern) }

func matchLocation(path, pattern string) bool { return pathmatch.Location(path, pattern) }

// toWebhookConfigs converts config.WebhookConfig to webhook.WebhookConfig.
func toWebhookConfigs(cfgs []config.WebhookConfig) []webhook.WebhookConfig {
	result := make([]webhook.WebhookConfig, len(cfgs))
	for i, cfg := range cfgs {
		events := make([]webhook.EventType, len(cfg.Events))
		for j, e := range cfg.Events {
			events[j] = webhook.EventType(e)
		}
		result[i] = webhook.WebhookConfig{
			URL:      cfg.URL,
			Events:   events,
			Headers:  cfg.Headers,
			Secret:   cfg.Secret,
			RetryMax: cfg.Retry,
			Timeout:  cfg.Timeout.Duration,
			Enabled:  cfg.Enabled,
		}
	}
	return result
}

// deriveSFTPPassword creates a unique per-domain SFTP password from the
// API key and domain name using HMAC-SHA256. This ensures that compromising
// one domain's SFTP password doesn't expose others.
// sftpHashEntry caches the bcrypt hash of one domain's derived SFTP
// password, keyed by a digest of that password so a changed api_key forces a
// re-hash.
type sftpHashEntry struct {
	sum  [32]byte
	hash string
}

// sftpUsersLocked builds the SFTP user table: one chrooted user per domain
// whose password is derived from the admin api_key. An empty key yields no
// users (fail closed). Hashes are reused while a domain's derived password is
// unchanged, because bcrypt at auth.BcryptCost costs about a second per user
// and this runs on every domain change. Caller must hold s.sftpMu.
func (s *Server) sftpUsersLocked(domains []config.Domain, apiKey string) map[string]sftpserver.User {
	users := make(map[string]sftpserver.User)
	if strings.TrimSpace(apiKey) == "" {
		s.sftpHashes = nil
		return users
	}
	// Every password is an HMAC of this key and the domain name, so a
	// placeholder shipped in the docs makes them all computable by anyone who
	// knows a hostname. Treat it as no key: nobody gets in until a real one is
	// set (F16201).
	if config.IsWeakAdminKey(apiKey) {
		s.logger.Warn("SFTP disabled: admin api_key is a well-known placeholder; set a unique key to enable SFTP logins")
		s.sftpHashes = nil
		return users
	}
	var appStore *apps.Store
	if s.appsMgr != nil {
		appStore = s.appsMgr.Store()
	}
	next := make(map[string]sftpHashEntry, len(domains))
	for _, d := range domains {
		root, err := domainroot.ForDomain(d, appStore)
		if err != nil {
			s.logger.Warn("SFTP domain root unavailable", "domain", d.Host, "error", err)
			continue
		}
		if root == "" {
			continue
		}
		// A unique password per domain, derived from API key + domain, so
		// compromising one doesn't expose all domains.
		domainPass := deriveSFTPPassword(apiKey, d.Host)
		sum := sha256.Sum256([]byte(domainPass))
		e, ok := s.sftpHashes[d.Host]
		if !ok || e.sum != sum {
			passHash, err := bcrypt.GenerateFromPassword([]byte(domainPass), auth.BcryptCost)
			if err != nil {
				s.logger.Warn("failed to hash SFTP password", "domain", d.Host, "error", err)
				continue
			}
			e = sftpHashEntry{sum: sum, hash: string(passHash)}
		}
		next[d.Host] = e
		users[d.Host] = sftpserver.User{Password: e.hash, Root: root}
	}
	s.sftpHashes = next
	return users
}

// pruneDomainStats drops analytics and per-domain metrics for hosts no longer
// configured. Without it a deleted domain's paths, referrers and visitor IPs
// stayed in memory and were shown to whichever tenant later re-added the same
// hostname (F760). Requests still in flight across the removal can record
// once more; the next domain change or reload drops them.
func (s *Server) pruneDomainStats(domains []config.Domain) {
	hosts := make([]string, 0, len(domains))
	for _, d := range domains {
		hosts = append(hosts, d.Host)
	}
	if s.analytics != nil {
		s.analytics.RetainHosts(hosts)
	}
	if s.metrics != nil {
		s.metrics.RetainDomains(hosts)
	}

	// Cached responses of a removed host belong to its previous owner; drop
	// them so the next tenant given the hostname is not served that content
	// until the TTL runs out (F2680).
	current := make(map[string]struct{}, len(hosts))
	sigs := make(map[string]string, len(domains))
	for _, d := range domains {
		h := domainutil.NormalizeDomainHostname(d.Host)
		current[h] = struct{}{}
		sigs[h] = domainContentSig(d)
	}
	s.pruneMu.Lock()
	var removed []string
	for h := range s.cacheHosts {
		if _, ok := current[h]; !ok {
			removed = append(removed, cache.SiteTag(h))
		}
	}
	// A host that stays but whose content source changed (another root, a
	// different type or upstream, new rewrites...) would otherwise keep serving
	// the old source's cached pages until the TTL ran out (F11100).
	for h, sig := range sigs {
		if old, ok := s.cacheSigs[h]; ok && old != sig {
			removed = append(removed, cache.SiteTag(h))
		}
	}
	s.cacheHosts = current
	s.cacheSigs = sigs
	s.pruneMu.Unlock()

	// Per-location rate-limit counters are keyed "<host>|<location>|<client>".
	// A removed domain's counters would otherwise stay for the whole window and
	// the hostname's next owner would start with the previous owner's spent
	// budget (F51200).
	configured := make(map[string]struct{}, len(domains))
	for _, d := range domains {
		configured[d.Host] = struct{}{}
	}
	s.locationLimiters.Range(func(k, _ any) bool {
		key, _ := k.(string)
		if host, _, ok := strings.Cut(key, "|"); ok {
			if _, live := configured[host]; !live {
				s.locationLimiters.Delete(k)
			}
		}
		return true
	})
	if s.cache != nil && len(removed) > 0 {
		s.cache.PurgeByTag(removed...)
	}
}

// domainContentSig fingerprints the settings that decide what a response from
// the domain contains. Guards (auth, ACL, rate limits) are left out: they run
// before the cache lookup, so changing them needs no purge.
func domainContentSig(d config.Domain) string {
	b, err := json.Marshal(struct {
		Type, Root       string
		Aliases          []string // A moved alias can still hit its previous owner's cached pages.
		PHP              config.PHPConfig
		App              config.AppConfig
		Cache            config.DomainCache
		Rewrites         []config.RewriteRule
		Htaccess         config.HtaccessConfig
		Headers          config.HeadersConfig
		ErrorPages       map[int]string
		Upstreams        []config.Upstream
		Canary           config.CanaryConfig
		Redirect         config.RedirectConfig
		TryFiles         []string
		SPAMode          bool
		IndexFiles       []string
		DirectoryListing bool
		ImageOpt         config.ImageOptimizationConfig
		Locations        []config.LocationConfig
	}{d.Type, d.Root, d.Aliases, d.PHP, d.App, d.Cache, d.Rewrites, d.Htaccess, d.Headers, d.ErrorPages,
		d.Proxy.Upstreams, d.Proxy.Canary, d.Redirect, d.TryFiles, d.SPAMode, d.IndexFiles, d.DirectoryListing,
		d.ImageOptimization, d.Locations})
	if err != nil {
		return "unmarshalable:" + d.Host // equal every time: no purge
	}
	return string(b)
}

// refreshSFTPUsers rebuilds the running SFTP server's user table from the
// current config. Start() built it once and nothing refreshed it, so a
// deleted domain kept its SFTP login and a rotated api_key kept the old
// passwords valid until restart (F715). It reads the config itself, under
// the shared config lock, so serialized refreshes always publish the latest
// state; callers must not hold that lock. Sessions already authenticated are
// not closed — only new logins see the change.
func (s *Server) refreshSFTPUsers() {
	s.sftpMu.Lock()
	defer s.sftpMu.Unlock()
	if s.sftpSrv == nil {
		return
	}
	mu := s.cfgMu()
	mu.RLock()
	domains := make([]config.Domain, len(s.config.Domains))
	copy(domains, s.config.Domains)
	apiKey := s.config.Global.Admin.APIKey
	mu.RUnlock()
	s.sftpSrv.UpdateUsers(s.sftpUsersLocked(domains, apiKey))
}

func deriveSFTPPassword(apiKey, domain string) string {
	mac := hmac.New(sha256.New, []byte(apiKey))
	mac.Write([]byte("sftp:" + domain))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// rateLimitEntry tracks per-location rate limit state.
type rateLimitEntry struct {
	mu          sync.Mutex
	windowStart time.Time
	count       int64
	lastAccess  time.Time
	// window is the limiter's window, so the janitor can tell a live counter
	// from an idle one (F48000). Zero (an entry nobody has hit yet) means no
	// live window.
	window time.Duration
}

// locationLimiterJanitor periodically evicts idle per-location rate-limit
// entries. Eviction is otherwise only opportunistic (on a repeat hit of the
// same key), so one-shot rotating source IPs (IPv6 /64, botnets) would accrete
// permanent entries and grow memory without bound (VULN-030).
func (s *Server) locationLimiterJanitor(ctx context.Context) {
	const idleTTL = 30 * time.Minute
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.sweepLocationLimiters(now, idleTTL)
		}
	}
}

// sweepLocationLimiters evicts the entries nobody has touched for longer than
// idleTTL and whose window is over. A counter whose window is still running is
// kept however old the window is: a limit such as "5 per hour" must not get a
// fresh quota in the middle of the hour just because the janitor ran (F48000).
func (s *Server) sweepLocationLimiters(now time.Time, idleTTL time.Duration) {
	s.locationLimiters.Range(func(key, val any) bool {
		entry := val.(*rateLimitEntry)
		entry.mu.Lock()
		live := entry.window > 0 && now.Sub(entry.windowStart) <= entry.window
		last := entry.lastAccess
		if last.IsZero() {
			last = entry.windowStart
		}
		idle := now.Sub(last)
		entry.mu.Unlock()
		if !live && idle > idleTTL {
			s.locationLimiters.Delete(key)
		}
		return true
	})
}

func enforceBasicAuth(w http.ResponseWriter, r *http.Request, host string, cfg config.BasicAuthConfig) bool {
	if !cfg.Enabled || len(cfg.Users) == 0 {
		return true
	}

	passed := false
	realm := cfg.Realm
	if realm == "" {
		realm = host
	}

	middleware.BasicAuth(cfg.Users, realm)(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		passed = true
	})).ServeHTTP(w, r)

	return passed
}

// compressionPolicyFor resolves the compression policy for a request from the
// domain it targets.
//
// The compression middleware sits above domain dispatch, so it cannot be given
// the domain up front; it looks it up by Host here instead. Requests that match
// no domain (admin API, health checks, unknown hosts) get the zero policy,
// which means the middleware defaults.
//
// domain.Compression used to be dead configuration: it was merged, validated
// and defaulted, but the chain hardcoded middleware.Gzip(1024) and read none of
// it. An operator could set min_size, algorithms or types and see no change.
func (s *Server) compressionPolicyFor(r *http.Request) middleware.CompressionPolicy {
	if s.vhosts == nil {
		return middleware.CompressionPolicy{}
	}
	domain := s.vhosts.Lookup(r.Host)
	if domain == nil {
		return middleware.CompressionPolicy{}
	}
	c := domain.Compression
	return middleware.CompressionPolicy{
		Disabled:   !c.CompressionEnabled(),
		MinSize:    c.MinSize,
		Types:      c.Types,
		Algorithms: c.Algorithms,
	}
}

// cfgMu returns the lock guarding *s.config: the admin API's lock when the
// admin server shares the config, otherwise the server's own.
func (s *Server) cfgMu() *sync.RWMutex {
	if s.cfgLock != nil {
		return s.cfgLock
	}
	return &s.configMu
}

// logConfigWarnings says what the loader noticed and could not act on: a key
// the schema does not have, a domains.d file naming no host. Both are dropped
// by the loader without failing it, so this line is the only sign that a
// setting the operator wrote is not in effect (F13504).
func logConfigWarnings(log *logger.Logger, cfg *config.Config) {
	if log == nil || cfg == nil {
		return
	}
	for _, w := range cfg.Warnings {
		log.Warn("config: " + w)
	}
}

// certExpiryMessage is the text of a cert_expiry alert; daysLeft is negative once
// the certificate has expired (F73261). One that UWAS does not renew was reported
// as "renewal failed" too, though nothing had been tried (F73337).
func certExpiryMessage(daysLeft int, renewed bool) string {
	why := "renewal failed"
	if !renewed {
		why = "UWAS does not renew it, install a new one"
	}
	switch {
	case daysLeft < 0:
		return "certificate has expired, " + why
	case daysLeft == 0:
		return "certificate expires in less than a day, " + why
	case daysLeft == 1:
		return "certificate expires in 1 day, " + why
	}
	return fmt.Sprintf("certificate expires in %d days, %s", daysLeft, why)
}
