package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/uwaserver/uwas/internal/admin/authmw"
	cfadmin "github.com/uwaserver/uwas/internal/admin/cloudflare"
	dbadmin "github.com/uwaserver/uwas/internal/admin/database"
	domainadmin "github.com/uwaserver/uwas/internal/admin/domain"
	phpadmin "github.com/uwaserver/uwas/internal/admin/php"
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
	"github.com/uwaserver/uwas/internal/deploy"
	"github.com/uwaserver/uwas/internal/install"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/mcp"
	"github.com/uwaserver/uwas/internal/metrics"
	"github.com/uwaserver/uwas/internal/middleware"
	"github.com/uwaserver/uwas/internal/monitor"
	"github.com/uwaserver/uwas/internal/phpmanager"
	"github.com/uwaserver/uwas/internal/preview"
	"github.com/uwaserver/uwas/internal/respond"
	"github.com/uwaserver/uwas/internal/router"
	uwastls "github.com/uwaserver/uwas/internal/tls"
	"github.com/uwaserver/uwas/internal/webhook"
)

// ReloadFunc is called when a config reload is requested.
type ReloadFunc func() error

// LogEntry represents a single access log entry stored in the ring buffer.
type LogEntry struct {
	Time       time.Time `json:"time"`
	Host       string    `json:"host"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Status     int       `json:"status"`
	Bytes      int64     `json:"bytes"`
	DurationMS float64   `json:"duration_ms"`
	Duration   string    `json:"duration"`
	RemoteAddr string    `json:"remote_addr"`
	Remote     string    `json:"remote"`
	UserAgent  string    `json:"user_agent,omitempty"`
}

type muxer interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
	Handle(string, http.Handler)
	ServeHTTP(http.ResponseWriter, *http.Request)
}

// Server is the admin REST API server.
type Server struct {
	config         *config.Config
	configMu       sync.RWMutex
	persistMu      sync.Mutex // serializes persistConfig so concurrent writes can't interleave temp+rename
	configPath     string
	auditRecordIP  atomic.Bool // mirrors Global.Audit.RecordIP; see SetAuditRecordIP
	logger         *logger.Logger
	metrics        *metrics.Collector
	analytics      *analytics.Collector
	cache          *cache.Engine
	reloadFn       ReloadFunc
	onDomainChange func()
	mux            muxer
	httpSrvMu      sync.RWMutex
	httpSrv        *http.Server

	monitor       *monitor.Monitor
	autoblocker   *autoblock.Blocker
	alerter       *alerting.Alerter
	phpMgr        *phpmanager.Manager
	appsMgr       *apps.Manager // standalone apps supervisor
	deployMgr     *deploy.Manager
	backupMgr     *backup.BackupManager
	bwMgr         *bandwidth.Manager
	cronMonitor   *cronjob.Monitor
	webhookMgr    *webhook.Manager
	mcpSrv        *mcp.Server
	tlsMgr        *uwastls.Manager
	unknownHT     *router.UnknownHostTracker
	previews      *preview.Store
	securityStats *middleware.SecurityStats
	cfRunner      *cfintegration.Runner

	// Sub-package handler instances (per-Server for test isolation).
	dbHandler     *dbadmin.Handler
	phpHandler    *phpadmin.Handler
	cfHandler     *cfadmin.Handler
	domainHandler *domainadmin.Handler

	// Global installation task manager (serializes apt/dpkg operations).
	// PHP install state lives entirely in taskMgr (queryable via ActiveByType("php")).
	taskMgr *install.Queue

	// In-memory log + audit ring buffers. Both are populated lazily in
	// initAudit / RecordLog. Tests reach into the buffer fields directly.
	logBuf   *ringBuffer[LogEntry]
	logMu    sync.RWMutex // guards logBuf lazy init in RecordLog
	auditBuf *ringBuffer[AuditEntry]
	auditMu  sync.RWMutex // guards auditBuf against stopAudit

	// 2FA pending setup (per-user, keyed by username)
	pendingTOTPMu sync.Mutex
	pendingTOTP   map[string]string

	// usedTOTPSteps maps a TOTP secret to the highest time-step already consumed
	// by a one-time 2FA operation (enable/disable) for that secret. It blocks
	// replay of a captured code within its ±skew validity window. It is per
	// secret: a different secret has never seen the step (F38001). It is NOT
	// applied to the per-request 2FA gate, where the same code is legitimately
	// presented on every request inside its 30s window.
	totpStepMu    sync.Mutex
	usedTOTPSteps map[string]int64

	// Rate limiting for auth failures
	rlMu      sync.Mutex
	rateLimit map[string]*rateLimitEntry
	// Per-username rate limiting (tracks failed logins by username).
	userRateLimits map[string]*rateLimitEntry
	rlDone         chan struct{}

	// Short-lived auth tickets for SSE/WebSocket (avoids token in URL query params).
	ticketMu sync.Mutex
	tickets  map[string]*authTicket

	// Cached expensive system info (apt updates, web root disk usage).
	sysInfoCacheMu    sync.Mutex
	sysInfoCacheTime  time.Time
	sysInfoPkgUpdates string
	sysInfoDiskUsed   int64
	sysInfoRefreshing atomic.Bool

	// Web-root disk usage for /system/resources (F14603): refreshed in the
	// background; diskUsedTime is guarded by sysInfoCacheMu.
	diskUsedTime   time.Time
	diskRefreshing atomic.Bool

	// Cached host facts shown by /system. uname/df/timedatectl used to be
	// spawned on every request (the dashboard polls every 10s, and any
	// authenticated user may call it), so they are cached (F1721).
	sysInfoHostOnce sync.Once
	sysInfoKernel   string
	sysInfoHostMu   sync.Mutex
	sysInfoHostTime time.Time
	sysInfoHost     map[string]any

	// Auth manager for multi-user support
	authMgr AuthManager

	// authMu guards authMgr: the manager is initialized lazily by
	// ensureAuthManagerFromConfig on the (public) bootstrap request path while
	// every authenticated request reads it via the authmw closures and the
	// require* helpers. Reads go through getAuthMgr.
	authMu sync.RWMutex

	// terminal is the web-terminal handler shared by every request, so its
	// session cap counts all sessions; see terminalHandler (F67502).
	terminalOnce sync.Once
	terminal     http.Handler
}

// AuthManager interface for authentication (implemented by auth.Manager)
type AuthManager interface {
	Authenticate(username, password string) (*auth.Session, error)
	AuthenticateFrom(username, password, clientIP string) (*auth.Session, error)
	AuthenticateAPIKey(key string) (*auth.User, error)
	ValidateSession(token string) (*auth.Session, error)
	Logout(token string)
	HasPermission(role auth.Role, perm auth.Permission) bool
	CanManageDomain(user *auth.User, domain string) bool
	GetUser(username string) (*auth.User, bool)
	GetUserByID(id string) (*auth.User, bool)
	ListUsers() []*auth.User
	CreateUser(username, email, password string, role auth.Role, domains []string) (*auth.User, error)
	CreateFirstAdmin(username, email, password string) (*auth.User, error)
	UpdateUser(username string, updates *auth.User) error
	DeleteUser(username string) error
	RegenerateAPIKey(username string) (string, error)
	ChangePassword(username, currentPassword, newPassword string) error
}

func New(cfg *config.Config, log *logger.Logger, m *metrics.Collector) *Server {
	// Wire the respond package logger so jsonError (and
	// any direct respond.Error callers) surface 5xx context to operators
	// via the same logger the rest of the admin server uses. Refs:
	// refactor.md A10, O6.
	respond.SetLogger(log)
	s := &Server{
		config:  cfg,
		logger:  log,
		metrics: m,
		mux:     http.NewServeMux(),
		taskMgr: install.New(),
	}
	if cfg != nil {
		s.auditRecordIP.Store(cfg.Global.Audit.RecordIP)
	}
	// admin.oauth is stored, merged and returned by the settings API, and no
	// OAuth login flow exists. Enabling it adds no sign-in method, and
	// allowed_emails restricts nothing — an operator who set both could
	// reasonably believe the panel is limited to those addresses. Say so.
	if cfg != nil && cfg.Global.Admin.OAuth.Enabled {
		log.Warn("admin.oauth.enabled is set but OAuth login is not implemented; " +
			"no OAuth sign-in is offered and allowed_emails does not restrict access — " +
			"the panel is protected by its existing authentication only")
	}

	s.cfRunner = cfintegration.NewRunner(log)
	s.initDBHandler()
	s.initCloudflareHandler()
	s.initPHPHandler() // initialize with nil manager; SetPHPManager upgrades it
	s.initDomainHandler()
	s.initAppsHandler()
	s.initSettingsHandler()
	s.initBackupHandler()
	s.initFilesHandler()
	s.initWPHandler()
	s.initDeployHandler()
	s.initAudit()
	if err := s.loadAuditLog(); err != nil {
		log.Warn("audit log restore failed", "error", err.Error())
	}
	s.registerRoutes()
	if err := s.loadCloudflareState(); err != nil {
		log.Error("cloudflare state load failed", "error", err.Error())
	}
	return s
}

// isExpensiveGET delegates to authmw.IsExpensiveGET (kept for test compat).
func isExpensiveGET(path string) bool { return authmw.IsExpensiveGET(path) }

// isAllowedOrigin delegates to authmw.IsAllowedOrigin (kept for test compat).
func isAllowedOrigin(origin string, r *http.Request) bool { return authmw.IsAllowedOrigin(origin, r) }

// authMiddleware builds the authmw middleware with the server's dependencies.
// Kept as a Server method so tests that call s.authMiddleware(handler) still work.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return authmw.New(authmw.Deps{
		GetAPIKey: func() string {
			s.configMu.RLock()
			defer s.configMu.RUnlock()
			return s.config.Global.Admin.APIKey
		},
		GetUsersEnabled: func() bool {
			s.configMu.RLock()
			defer s.configMu.RUnlock()
			return s.config.Global.Users.Enabled
		},
		GetTOTPSecret: func() string {
			s.configMu.RLock()
			defer s.configMu.RUnlock()
			return s.config.Global.Admin.TOTPSecret
		},
		AuthByKey: func(key string) (*auth.User, error) {
			if s.getAuthMgr() != nil {
				return s.getAuthMgr().AuthenticateAPIKey(key)
			}
			return nil, fmt.Errorf("auth manager not configured")
		},
		ValidateSess: func(token string) (*auth.Session, error) {
			if s.getAuthMgr() != nil {
				return s.getAuthMgr().ValidateSession(token)
			}
			return nil, fmt.Errorf("auth manager not configured")
		},
		GetUserByID: func(id string) (*auth.User, bool) {
			if s.getAuthMgr() != nil {
				return s.getAuthMgr().GetUserByID(id)
			}
			return nil, false
		},
		CheckRateLimit: func(ip string) bool {
			return s.checkRateLimit(ip, "")
		},
		RecordFailure: func(ip string) {
			s.recordAuthFailure(ip, "")
		},
		RedeemTicket: func(ticket string) (string, bool) {
			return s.redeemTicket(ticket)
		},
		RedeemTicketEx: s.redeemTicketEx,
		// The per-request gate must accept the code the client keeps sending for
		// as long as it is valid; burning the step is for the one-time 2FA
		// operations only (see usedTOTPSteps).
		ValidateTOTP: func(secret, code string) bool {
			ok, _ := ValidateTOTP(secret, code)
			return ok
		},
	}, s.readOnlyRoleGate(next))
}

// readOnlyRoleGate refuses every change by a role that may not update domains.
// Many handlers only ask whose domain it is, so a new route is covered here
// without having to ask for the role as well (F73783). Under /auth/ the
// handlers decide: a user signs out and changes their own password and API key.
func (s *Server) readOnlyRoleGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, signedIn := auth.UserFromContext(r.Context()) // not on public endpoints
		if signedIn && r.Method != http.MethodGet && r.Method != http.MethodHead &&
			!strings.HasPrefix(r.URL.Path, "/api/v1/auth/") &&
			!s.requirePermission(w, r, auth.PermDomainUpdate) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isWeakAdminKey reports whether key is a well-known placeholder value. The
// list lives in config (config.IsWeakAdminKey) so the admin API, reload and
// the live settings update cannot disagree about it.
func isWeakAdminKey(key string) bool { return config.IsWeakAdminKey(key) }

// isLoopbackListenAddr reports whether the host portion of a "host:port"
// listen address binds only to loopback. It accepts "127.0.0.1", "::1", and
// the literal "localhost". A bare ":port" or "0.0.0.0:port" binds to all
// interfaces and is treated as non-loopback. See config.IsLoopbackListenAddr.
func isLoopbackListenAddr(addr string) bool { return config.IsLoopbackListenAddr(addr) }

// adminExposureError reports why an admin API listening on addr must not run
// with this key and multi-user setting, or nil when it may: a public listener
// with no credentials exposes the whole API to anyone, and one behind a
// well-known placeholder key exposes it to anyone who guesses. Start refuses to
// bind on it; PUT /settings refuses to save it (F16400).
func adminExposureError(addr, apiKey string, multiUser bool) error {
	return config.AdminExposureError(addr, apiKey, multiUser)
}

// Start starts the admin API server.
func (s *Server) Start() error {
	s.configMu.RLock()
	addr := s.config.Global.Admin.Listen
	apiKey := s.config.Global.Admin.APIKey
	multiUserEnabled := s.config.Global.Users.Enabled
	s.configMu.RUnlock()
	if addr == "" {
		addr = "127.0.0.1:9443"
	}

	// If no credentials are configured, the auth middleware injects a virtual
	// admin user for backward compatibility with first-run setups. That is
	// safe only as long as the listener is bound to loopback — otherwise the
	// entire 221-endpoint API is publicly exposed with no authentication.
	// Refuse to bind in that case and tell the operator how to recover. A
	// non-empty but well-known placeholder key on a public listener is no
	// better than no key at all. adminExposureError is shared with the live
	// settings update so the two cannot disagree (F16400).
	if err := adminExposureError(addr, apiKey, multiUserEnabled); err != nil {
		return err
	}
	if apiKey == "" && !multiUserEnabled {
		s.logger.Warn("admin API has no credentials configured — every request will be granted admin role",
			"listen", addr,
			"fix", "set global.admin.api_key or enable global.users.enabled")
	}
	s.startSavedTunnels()

	httpSrv := &http.Server{
		Handler:      middleware.RequestID()(s.authMiddleware(requireJSONMiddleware(s.mux))),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 5 * time.Minute, // SSE, DB export, backup can take minutes
	}
	s.httpSrvMu.Lock()
	s.httpSrv = httpSrv
	s.httpSrvMu.Unlock()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	// ServeTLS can fail while loading the certificate, before Serve takes
	// ownership of the listener. Retain cleanup ownership for every return path;
	// the extra Close after Serve is harmless.
	defer ln.Close()

	// Use TLS if certificate is configured
	s.configMu.RLock()
	tlsCert := s.config.Global.Admin.TLSCert
	tlsKey := s.config.Global.Admin.TLSKey
	s.configMu.RUnlock()

	if tlsCert != "" && tlsKey != "" {
		s.logger.Info("admin API listening (TLS)", "address", addr)
		return httpSrv.ServeTLS(ln, tlsCert, tlsKey)
	}

	s.logger.Info("admin API listening", "address", addr)
	return httpSrv.Serve(ln)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	checks := make(map[string]string)
	overallStatus := "ok"

	// Cache health
	if s.cache != nil {
		checks["cache"] = "ok"
	} else {
		checks["cache"] = "disabled"
	}

	// Monitor health
	if s.monitor != nil {
		checks["monitor"] = "ok"
	} else {
		checks["monitor"] = "disabled"
	}

	// Backup manager
	if s.backupMgr != nil {
		checks["backup"] = "ok"
	} else {
		checks["backup"] = "disabled"
	}

	// Domain count
	s.configMu.RLock()
	domainCount := len(s.config.Domains)
	s.configMu.RUnlock()

	resp := HealthResponse{
		Status:      overallStatus,
		Uptime:      humanDuration(time.Since(s.metrics.StartTime)),
		UptimeSecs:  time.Since(s.metrics.StartTime).Seconds(),
		Domains:     domainCount,
		Requests:    s.metrics.RequestsTotal.Load(),
		ActiveConns: s.metrics.ActiveConns.Load(),
		Checks:      checks,
		Version:     build.Version,
	}

	jsonResponse(w, resp)
}

// featureStatus describes whether an optional subsystem is wired up at runtime.
type featureStatus struct {
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason,omitempty"`
}

// handleFeatures reports which optional subsystems are initialized. Used by
// dashboard pages to show a "feature not enabled" banner instead of a
// misleading empty list. Read-only; does not require admin.
func (s *Server) handleFeatures(w http.ResponseWriter, r *http.Request) {
	disabled := func(reason string) featureStatus { return featureStatus{Enabled: false, Reason: reason} }
	enabled := featureStatus{Enabled: true}

	out := map[string]featureStatus{}

	if s.appsMgr == nil {
		out["apps"] = disabled("App supervisor not initialized")
	} else {
		out["apps"] = enabled
	}
	if s.bwMgr == nil {
		out["bandwidth"] = disabled("Bandwidth manager not initialized — set bandwidth.enabled in uwas.yaml")
	} else {
		out["bandwidth"] = enabled
	}
	if s.cronMonitor == nil {
		out["cron_monitor"] = disabled("Cron monitor not initialized — set cron.enabled in uwas.yaml")
	} else {
		out["cron_monitor"] = enabled
	}
	if s.unknownHT == nil {
		out["unknown_domains"] = disabled("Unknown-host tracker disabled in config")
	} else {
		out["unknown_domains"] = enabled
	}
	if s.securityStats == nil {
		out["security_stats"] = disabled("Security stats collector not initialized")
	} else {
		out["security_stats"] = enabled
	}
	if s.deployMgr == nil {
		out["deploys"] = disabled("Deploy manager not initialized")
	} else {
		out["deploys"] = enabled
	}
	if s.backupMgr == nil {
		out["backups"] = disabled("Backup manager not initialized")
	} else {
		out["backups"] = enabled
	}
	if s.webhookMgr == nil {
		out["webhooks"] = disabled("Webhook manager not initialized")
	} else {
		out["webhooks"] = enabled
	}
	if s.tlsMgr == nil {
		out["tls"] = disabled("TLS manager not initialized")
	} else {
		out["tls"] = enabled
	}
	if s.alerter == nil {
		out["alerting"] = disabled("Alerter not initialized")
	} else {
		out["alerting"] = enabled
	}
	if s.monitor == nil {
		out["uptime_monitor"] = disabled("Uptime monitor not initialized")
	} else {
		out["uptime_monitor"] = enabled
	}
	if s.phpMgr == nil {
		out["php"] = disabled("PHP manager not initialized")
	} else {
		out["php"] = enabled
	}

	jsonResponse(w, out)
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)

	hostname, _ := os.Hostname()

	result := map[string]any{
		"version":      build.Version,
		"commit":       build.Commit,
		"go_version":   runtime.Version(),
		"os":           runtime.GOOS,
		"arch":         runtime.GOARCH,
		"hostname":     hostname,
		"cpus":         runtime.NumCPU(),
		"goroutines":   runtime.NumGoroutine(),
		"memory_alloc": memStats.Alloc,
		"memory_sys":   memStats.Sys,
		"gc_cycles":    memStats.NumGC,
		"pid":          os.Getpid(),
		"uptime":       humanDuration(time.Since(s.metrics.StartTime)),
		"uptime_secs":  time.Since(s.metrics.StartTime).Seconds(),
	}

	// Container runtime detection. Exposed to the dashboard so operators can
	// see at a glance whether UWAS is running in a container (where healthcheck
	// + volume seeding apply) or on bare metal. .dockerenv is the simplest
	// signal; /proc/1/cgroup covers Podman/k8s and cgroup v2 unified hierarchies.
	if _, err := os.Stat("/.dockerenv"); err == nil {
		result["container"] = "docker"
	} else if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		cg := string(data)
		switch {
		case strings.Contains(cg, "docker"), strings.Contains(cg, "containerd"):
			result["container"] = "docker"
		case strings.Contains(cg, "lxc"):
			result["container"] = "lxc"
		case strings.Contains(cg, "kubepods"):
			result["container"] = "kubernetes"
		}
	}
	if result["container"] == nil {
		result["container"] = "none"
	}

	// Running as non-root? (UID != 0). The Docker image runs as the `uwas`
	// user; this flag lets the dashboard confirm the hardening is active.
	if os.Getuid() != 0 {
		result["non_root"] = true
	} else {
		result["non_root"] = false
	}

	// OS-level info (Linux)
	if runtime.GOOS == "linux" {
		if data, err := os.ReadFile("/etc/os-release"); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "PRETTY_NAME=") {
					result["os_name"] = strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), "\"")
				}
			}
		}
		s.sysInfoHostOnce.Do(func() {
			if out, err := sysInfoOutput("uname", "-r"); err == nil {
				s.sysInfoKernel = strings.TrimSpace(string(out))
			}
		})
		if s.sysInfoKernel != "" {
			result["kernel"] = s.sysInfoKernel
		}
		// Total RAM
		if data, err := os.ReadFile("/proc/meminfo"); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "MemTotal:") {
					fields := strings.Fields(line)
					if len(fields) >= 2 {
						if kb, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
							result["ram_total_bytes"] = kb * 1024
							result["ram_total_human"] = formatDiskSize(kb * 1024)
						}
					}
				}
				if strings.HasPrefix(line, "MemAvailable:") {
					fields := strings.Fields(line)
					if len(fields) >= 2 {
						if kb, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
							result["ram_available_bytes"] = kb * 1024
							result["ram_available_human"] = formatDiskSize(kb * 1024)
						}
					}
				}
			}
		}
		// Load average
		if data, err := os.ReadFile("/proc/loadavg"); err == nil {
			fields := strings.Fields(string(data))
			if len(fields) >= 3 {
				result["load_1m"] = fields[0]
				result["load_5m"] = fields[1]
				result["load_15m"] = fields[2]
			}
		}
		// Disk total/free for root partition and timezone: short-lived cache.
		for k, v := range s.sysInfoHostFacts() {
			result[k] = v
		}
		// Package updates + web-root disk usage, cached for 10 minutes. The
		// refresh runs OUTSIDE sysInfoCacheMu: `apt list` can stall for
		// minutes (unattended-upgrades holding its lock), and this handler is
		// polled every 10s — holding the lock across the subprocess stalled
		// every concurrent /system request for that long. A CAS'd refreshing
		// flag single-flights the work; concurrent requests serve the current
		// snapshot immediately instead of queueing behind the subprocess.
		s.sysInfoCacheMu.Lock()
		stale := time.Since(s.sysInfoCacheTime) > 10*time.Minute
		refreshing := stale && s.sysInfoRefreshing.CompareAndSwap(false, true)
		pkgUpdates := s.sysInfoPkgUpdates
		s.sysInfoCacheMu.Unlock()

		if refreshing {
			// The refresh runs in the background (F1720): `apt list` plus a
			// web-root walk can take many seconds, and the request that wins
			// the single-flight CAS used to wait for both before answering.
			s.configMu.RLock()
			wr := s.config.Global.WebRoot
			s.configMu.RUnlock()
			go s.refreshSysInfoCache(wr)
		}
		if pkgUpdates != "" {
			result["package_updates"] = pkgUpdates
		}
	}

	// Web root and domain count
	s.configMu.RLock()
	webRoot := s.config.Global.WebRoot
	domainCount := len(s.config.Domains)
	s.configMu.RUnlock()

	result["web_root"] = webRoot
	result["domain_count"] = domainCount

	s.sysInfoCacheMu.Lock()
	diskUsedCached := s.sysInfoDiskUsed
	s.sysInfoCacheMu.Unlock()
	if diskUsedCached > 0 {
		result["disk_used_bytes"] = diskUsedCached
		result["disk_used_human"] = formatDiskSize(diskUsedCached)
	}

	jsonResponse(w, result)
}

// refreshSysInfoCache recomputes the cached package-update count and web-root
// disk usage. The apt and walk work stays outside sysInfoCacheMu; only the
// field commit is guarded.
func (s *Server) refreshSysInfoCache(webRoot string) {
	defer s.sysInfoRefreshing.Store(false)
	refreshCtx, cancelRefresh := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancelRefresh()
	pkgUpdates := ""
	if out, err := exec.CommandContext(refreshCtx, "bash", "-c", "apt list --upgradable 2>/dev/null | grep -c upgradable || true").Output(); err == nil {
		pkgUpdates = strings.TrimSpace(string(out))
	}
	duFresh, duOK := int64(0), false
	if webRoot != "" {
		if du, err := diskUsageFn(webRoot); err == nil {
			duFresh, duOK = du, true
		}
	}
	s.sysInfoCacheMu.Lock()
	if pkgUpdates != "" {
		s.sysInfoPkgUpdates = pkgUpdates
	}
	if duOK {
		s.sysInfoDiskUsed = duFresh
	}
	s.sysInfoCacheTime = time.Now()
	s.sysInfoCacheMu.Unlock()
}

const (
	sysInfoCmdTimeout = 5 * time.Second
	sysInfoHostTTL    = 15 * time.Second
)

// sysInfoOutput runs a short host-inspection command with a timeout so a
// wedged binary (timedatectl waiting on dbus, df on a stale mount) cannot
// hold a /system request open.
func sysInfoOutput(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sysInfoCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

// sysInfoHostFacts returns root-partition disk figures and the timezone,
// refreshed at most once per sysInfoHostTTL. Callers must not modify the map.
func (s *Server) sysInfoHostFacts() map[string]any {
	s.sysInfoHostMu.Lock()
	defer s.sysInfoHostMu.Unlock()
	if s.sysInfoHost != nil && time.Since(s.sysInfoHostTime) < sysInfoHostTTL {
		return s.sysInfoHost
	}
	facts := map[string]any{}
	if out, err := sysInfoOutput("df", "-B1", "/"); err == nil {
		lines := strings.Split(string(out), "\n")
		if len(lines) >= 2 {
			fields := strings.Fields(lines[1])
			if len(fields) >= 4 {
				if total, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
					facts["disk_total_bytes"] = total
					facts["disk_total_human"] = formatDiskSize(total)
				}
				if used, err := strconv.ParseInt(fields[2], 10, 64); err == nil {
					facts["disk_root_used_bytes"] = used
				}
				if free, err := strconv.ParseInt(fields[3], 10, 64); err == nil {
					facts["disk_free_bytes"] = free
					facts["disk_free_human"] = formatDiskSize(free)
				}
			}
		}
	}
	if out, err := sysInfoOutput("timedatectl", "show", "--property=Timezone", "--value"); err == nil {
		facts["timezone"] = strings.TrimSpace(string(out))
	} else if tz, err := os.Readlink("/etc/localtime"); err == nil {
		if idx := strings.Index(tz, "zoneinfo/"); idx >= 0 {
			facts["timezone"] = tz[idx+9:]
		}
	}
	s.sysInfoHost, s.sysInfoHostTime = facts, time.Now()
	return facts
}

func formatDiskSize(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	p50, p95, p99, max := s.metrics.Percentiles()
	// Per-handler latency percentiles surfaced for the Metrics dashboard
	// so operators can compare "static p99 = 5ms" vs "proxy p99 = 800ms"
	// without scraping Prometheus. Refs: refactor.md O4.
	handlerLatency := make(map[string]HandlerLatency, 5)
	for _, h := range []string{"static", "php", "proxy", "redirect", "app"} {
		hp50, hp95, hp99, hmax := s.metrics.HandlerPercentiles(h)
		handlerLatency[h] = HandlerLatency{
			P50Ms: hp50 * 1000,
			P95Ms: hp95 * 1000,
			P99Ms: hp99 * 1000,
			MaxMs: hmax * 1000,
		}
	}
	jsonResponse(w, MetricsResponse{
		RequestsTotal:  s.metrics.RequestsTotal.Load(),
		CacheHits:      s.metrics.CacheHits.Load(),
		CacheMisses:    s.metrics.CacheMisses.Load(),
		ActiveConns:    s.metrics.ActiveConns.Load(),
		BytesSent:      s.metrics.BytesSent.Load(),
		Uptime:         humanDuration(time.Since(s.metrics.StartTime)),
		SlowRequests:   s.metrics.SlowRequests.Load(),
		LatencyP50Ms:   p50 * 1000,
		LatencyP95Ms:   p95 * 1000,
		LatencyP99Ms:   p99 * 1000,
		LatencyMaxMs:   max * 1000,
		HandlerLatency: handlerLatency,
	})
}

func (s *Server) handleStatsDomains(w http.ResponseWriter, r *http.Request) {
	// Per-domain scoping: non-admins only see their own domains' stats.
	snap := s.metrics.DomainStatsSnapshot()
	filtered := make(map[string]map[string]int64, len(snap))
	for host, stats := range snap {
		if s.canAccessDomain(r, host) {
			filtered[host] = stats
		}
	}
	jsonResponse(w, filtered)
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	// Return sanitized config (no secrets)
	s.configMu.RLock()
	summary := ConfigSummaryResponse{
		Global: ConfigGlobalSummary{
			WorkerCount:    s.config.Global.WorkerCount,
			MaxConnections: s.config.Global.MaxConnections,
			LogLevel:       s.config.Global.LogLevel,
			LogFormat:      s.config.Global.LogFormat,
		},
		DomainCount: len(s.config.Domains),
	}
	s.configMu.RUnlock()
	jsonResponse(w, summary)
}

// SetCache sets the cache engine for purge operations.
func (s *Server) SetCache(c *cache.Engine) { s.cache = c }

// SetAnalytics sets the analytics collector and registers analytics routes.
func (s *Server) SetAnalytics(a *analytics.Collector) {
	s.analytics = a
	_, hostHandler := a.Handler()
	s.mux.HandleFunc("GET /api/v1/analytics", func(w http.ResponseWriter, r *http.Request) {
		// Per-domain scoping: non-admins only see their own domains' analytics.
		snaps := a.GetAll()
		filtered := make([]analytics.Snapshot, 0, len(snaps))
		for _, snap := range snaps {
			if s.canAccessDomain(r, snap.Host) {
				filtered = append(filtered, snap)
			}
		}
		jsonResponse(w, filtered)
	})
	s.mux.HandleFunc("GET /api/v1/analytics/{host}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireDomainAccess(w, r, r.PathValue("host"), "analytics.read") {
			return
		}
		hostHandler(w, r)
	})
}

// Analytics returns the analytics collector, if set.
func (s *Server) Analytics() *analytics.Collector { return s.analytics }

// SetMonitor sets the uptime monitor for the /api/v1/monitor endpoint.
func (s *Server) SetMonitor(m *monitor.Monitor) { s.monitor = m }

func (s *Server) handleMonitor(w http.ResponseWriter, r *http.Request) {
	if s.monitor == nil {
		jsonError(w, "monitor not enabled", http.StatusNotImplemented)
		return
	}
	if !s.requireAdmin(w, r) {
		return
	}
	// Per-domain scoping: non-admins only see their own domains' uptime.
	results := s.monitor.Results()
	filtered := make([]monitor.HealthResult, 0, len(results))
	for _, res := range results {
		if s.canAccessDomain(r, res.Host) {
			filtered = append(filtered, res)
		}
	}
	jsonResponse(w, filtered)
}

// SetAlerter sets the alerting engine for the /api/v1/alerts endpoint.
func (s *Server) SetAlerter(a *alerting.Alerter) { s.alerter = a }

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	if s.alerter == nil {
		jsonError(w, "alerting not enabled", http.StatusNotImplemented)
		return
	}
	// Per-domain scoping: non-admins only see alerts for their own domains.
	// Alerts without a Host (global/system alerts) are admin-only.
	alerts := s.alerter.Alerts()
	filtered := make([]alerting.Alert, 0, len(alerts))
	for _, a := range alerts {
		if a.Host != "" && s.canAccessDomain(r, a.Host) {
			filtered = append(filtered, a)
		} else if a.Host == "" && s.isAdmin(r) {
			filtered = append(filtered, a)
		}
	}
	jsonResponse(w, filtered)
}

// --- Task API handlers ---

func (s *Server) handleTaskList(w http.ResponseWriter, r *http.Request) {
	// Install task output is global system command output and may contain paths,
	// package names, repository details, or command diagnostics.
	if !s.requireAdmin(w, r) {
		return
	}
	tasks := s.taskMgr.List()
	if tasks == nil {
		tasks = []install.Task{}
	}
	limit, offset := parsePagination(r)
	tasks, total := paginateSlice(tasks, limit, offset)
	w.Header().Set("Content-Type", "application/json")
	jsonEncode(w, map[string]any{
		"items":  tasks,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func (s *Server) handleTaskGet(w http.ResponseWriter, r *http.Request) {
	// Individual task records include the same global command output as the list.
	if !s.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	task := s.taskMgr.Get(id)
	if task == nil {
		jsonError(w, "task not found", http.StatusNotFound)
		return
	}
	jsonResponse(w, task)
}

// HTTPServer returns the underlying http.Server for shutdown during upgrades.
func (s *Server) HTTPServer() *http.Server {
	s.httpSrvMu.RLock()
	defer s.httpSrvMu.RUnlock()
	return s.httpSrv
}

// persistDomainPHPOverrides saves the current in-memory PHP config overrides
// for a domain into its domains.d/*.yaml file so they survive server restarts.
func (s *Server) persistDomainPHPOverrides(domain string) { _ = s.persistDomainPHPOverridesErr(domain) }

// persistDomainPHPOverridesErr is persistDomainPHPOverrides reporting why the
// domain file could not be rewritten.
func (s *Server) persistDomainPHPOverridesErr(domain string) error {
	if s.phpMgr == nil {
		return nil
	}
	overrides := s.phpMgr.GetDomainConfig(domain)
	// Keep the in-memory config in step with the file: persistConfig rewrites
	// every domain file from s.config, so a stale copy here would drop the
	// overrides the next time any domain or setting is saved.
	live := make(map[string]string, len(overrides))
	for k, v := range overrides {
		live[k] = v
	}
	known := false
	s.configMu.Lock()
	for i := range s.config.Domains {
		if sameConfiguredHost(s.config.Domains[i].Host, domain) {
			s.config.Domains[i].PHP.ConfigOverrides = live
			known = true
			break
		}
	}
	s.configMu.Unlock()
	if known && s.configPath != "" && !s.hasOwnDomainFile(domain) {
		// Defined in uwas.yaml or in a file listing several domains: a whole
		// save stores it where it belongs (F73228).
		if err := s.persistConfig(); err != nil {
			s.logger.Warn("cannot persist PHP overrides", "domain", domain, "error", err)
			return fmt.Errorf("persist PHP overrides: %w", err)
		}
		return nil
	}
	// The read-modify-write below must not interleave with persistConfig, or a
	// domain file it just wrote would be overwritten with the stale copy read here.
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	path, err := s.storedDomainFile(domain)
	if err != nil {
		s.logger.Warn("cannot persist PHP overrides: bad domain path", "domain", domain, "error", err)
		return fmt.Errorf("persist PHP overrides: bad domain path: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		s.logger.Warn("cannot persist PHP overrides: read failed", "domain", domain, "error", err)
		return fmt.Errorf("persist PHP overrides: read failed: %w", err)
	}
	var domCfg config.Domain
	if err := yaml.Unmarshal(data, &domCfg); err != nil {
		s.logger.Warn("cannot persist PHP overrides: parse failed", "domain", domain, "error", err)
		return fmt.Errorf("persist PHP overrides: parse failed: %w", err)
	}
	domCfg.PHP.ConfigOverrides = overrides
	out, err := yaml.Marshal(&domCfg)
	if err != nil {
		s.logger.Warn("cannot persist PHP overrides: marshal failed", "domain", domain, "error", err)
		return fmt.Errorf("persist PHP overrides: marshal failed: %w", err)
	}
	if err := atomicWriteFile(path, out, 0600); err != nil {
		s.logger.Warn("cannot persist PHP overrides: write failed", "domain", domain, "error", err)
		return fmt.Errorf("persist PHP overrides: write failed: %w", err)
	}
	s.logger.Info("persisted PHP config overrides", "domain", domain, "count", len(overrides))
	return nil
}

// Close releases background resources used by the admin module.
func (s *Server) Close() {
	s.stopAudit()
	if s.taskMgr != nil {
		s.taskMgr.Stop()
	}
	// Stop cloudflared connectors with the admin module, like shutdown stops
	// app and PHP processes; otherwise they outlive uwas untracked (F820).
	if s.cfRunner != nil {
		if err := s.cfRunner.StopAll(); err != nil {
			s.logger.Warn("failed to stop cloudflared tunnels", "error", err)
		}
	}
}

// ConfigLocks returns the locks that guard the shared *config.Config: the
// RWMutex every admin reader and writer takes, and the mutex that serializes
// persistConfig. The main server applies a reload under these same locks so a
// reload cannot overwrite (or race) an admin write to the config both sides
// share.
func (s *Server) ConfigLocks() (*sync.RWMutex, *sync.Mutex) { return &s.configMu, &s.persistMu }

// SetReloadFunc sets the callback for config reload.
func (s *Server) SetReloadFunc(fn ReloadFunc) { s.reloadFn = fn }

func (s *Server) handleReload(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if s.reloadFn == nil {
		s.recordAuditR(r, "config.reload", "reload not supported", false)
		jsonError(w, "reload not supported", http.StatusNotImplemented)
		return
	}
	if err := s.reloadFn(); err != nil {
		s.recordAuditR(r, "config.reload", "error: "+err.Error(), false)
		jsonError(w, "reload failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "config.reload", "", true)
	jsonResponse(w, map[string]string{"status": "reloaded"})
}

func (s *Server) handleCachePurge(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if s.cache == nil {
		s.recordAuditR(r, "cache.purge", "cache not enabled", false)
		jsonError(w, "cache not enabled", http.StatusNotImplemented)
		return
	}

	var req struct {
		Tag  string `json:"tag"`
		Host string `json:"host"`
	}
	// Body is optional — nil/empty means "purge all". Anything else must
	// decode cleanly into the fields above: a malformed body, a wrong type or
	// an unknown field ({"domain":...} and {"tags":[...]} are documented in
	// older specs) used to leave tag and host empty and wipe every tenant's
	// cache instead of the one the caller meant.
	if r.Body != nil {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			s.recordAuditR(r, "cache.purge", "invalid request body", false)
			jsonError(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
			return
		}
	}

	// Purging a domain is expressed as a host, not as a tag. Callers used to
	// build `site:<host>` themselves, which meant every client had to know how
	// the server tags entries — and got it wrong. The server owns that mapping
	// now, through the same normalization the cache key uses.
	tag := req.Tag
	scope := "tag: " + req.Tag
	if req.Host != "" {
		if !s.canAccessDomain(r, req.Host) {
			s.recordAuditR(r, "cache.purge", "host: "+req.Host+" (forbidden)", false)
			jsonError(w, "forbidden", http.StatusForbidden)
			return
		}
		tag = cache.SiteTag(req.Host)
		scope = "host: " + req.Host
	}

	if tag != "" {
		count, err := s.cache.PurgeTags(tag)
		if err != nil {
			s.recordAuditR(r, "cache.purge", scope+": "+err.Error(), false)
			jsonError(w, "cache not fully purged: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.recordAuditR(r, "cache.purge", scope, true)
		jsonResponse(w, CachePurgeResponse{Status: "purged", Tag: tag, Host: req.Host, Count: count})
	} else {
		if err := s.cache.PurgeAll(); err != nil {
			s.recordAuditR(r, "cache.purge", "all: "+err.Error(), false)
			jsonError(w, "cache not fully purged: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.recordAuditR(r, "cache.purge", "all", true)
		jsonResponse(w, map[string]string{"status": "all purged"})
	}
}

func (s *Server) handleCacheStats(w http.ResponseWriter, r *http.Request) {
	if s.cache == nil {
		// A domain can show "Cache On" while the global cache is off, which
		// makes its setting inert; list those so the page can say so (#159).
		var withCache []string
		s.configMu.RLock()
		for _, d := range s.config.Domains {
			if d.Cache.Enabled && s.canAccessDomain(r, d.Host) {
				withCache = append(withCache, d.Host)
			}
		}
		s.configMu.RUnlock()
		jsonResponse(w, CacheDisabledResponse{
			Enabled:          false,
			Message:          "cache not enabled",
			DomainsWithCache: withCache,
		})
		return
	}

	cacheStats := s.cache.Stats()

	// Per-domain cache info, scoped to the domains the caller may access
	// (matching handleStatsDomains and the analytics handlers).
	s.configMu.RLock()
	domainCacheInfo := make([]CacheDomainInfo, 0)
	for _, d := range s.config.Domains {
		if !s.canAccessDomain(r, d.Host) {
			continue
		}
		dc := CacheDomainInfo{
			Host:    d.Host,
			Enabled: d.Cache.Enabled,
			TTL:     d.Cache.TTL,
			Tags:    d.Cache.Tags,
		}
		if len(d.Cache.Rules) > 0 {
			rules := make([]CacheRuleSummary, 0, len(d.Cache.Rules))
			for _, rule := range d.Cache.Rules {
				rules = append(rules, CacheRuleSummary{
					Match:  rule.Match,
					TTL:    rule.TTL,
					Bypass: rule.Bypass,
				})
			}
			dc.Rules = rules
		}
		domainCacheInfo = append(domainCacheInfo, dc)
	}
	s.configMu.RUnlock()

	total := cacheStats["hits"] + cacheStats["misses"]
	var hitRate float64
	if total > 0 {
		hitRate = float64(cacheStats["hits"]) / float64(total) * 100
	}

	jsonResponse(w, CacheStatsResponse{
		Enabled:   true,
		Hits:      cacheStats["hits"],
		Misses:    cacheStats["misses"],
		Stales:    cacheStats["stales"],
		Entries:   cacheStats["entries"],
		UsedBytes: cacheStats["used_bytes"],
		HitRate:   fmt.Sprintf("%.1f%%", hitRate),
		Domains:   domainCacheInfo,
	})
}

// handleSSEStats streams server stats as Server-Sent Events every second.
func (s *Server) handleSSEStats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// Remove the write deadline so the SSE stream is not killed by WriteTimeout.
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Time{})

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	// Send an initial event immediately so the client doesn't wait 1s.
	s.writeSSEStats(w, flusher)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			s.writeSSEStats(w, flusher)
		}
	}
}

func (s *Server) writeSSEStats(w http.ResponseWriter, flusher http.Flusher) {
	p50, p95, p99, max := s.metrics.Percentiles()
	stats := map[string]any{
		"requests_total": s.metrics.RequestsTotal.Load(),
		"cache_hits":     s.metrics.CacheHits.Load(),
		"cache_misses":   s.metrics.CacheMisses.Load(),
		"active_conns":   s.metrics.ActiveConns.Load(),
		"bytes_sent":     s.metrics.BytesSent.Load(),
		"uptime":         humanDuration(time.Since(s.metrics.StartTime)),
		"slow_requests":  s.metrics.SlowRequests.Load(),
		"latency_p50_ms": p50 * 1000,
		"latency_p95_ms": p95 * 1000,
		"latency_p99_ms": p99 * 1000,
		"latency_max_ms": max * 1000,
	}
	data, _ := json.Marshal(stats)
	fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

// handleSSELogs streams new log entries as Server-Sent Events.
func (s *Server) handleSSELogs(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Time{})

	// Optional domain filter
	domainFilter := r.URL.Query().Get("domain")

	// Track last seen position
	var lastSeen int
	s.logMu.RLock()
	buf := s.logBuf
	s.logMu.RUnlock()
	if buf != nil {
		lastSeen, _ = buf.PosAndEntries()
	}

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			s.logMu.RLock()
			buf = s.logBuf
			s.logMu.RUnlock()
			if buf == nil {
				continue
			}
			pos, newEntries := buf.Since(lastSeen)
			lastSeen = pos
			if len(newEntries) == 0 {
				continue
			}

			for _, e := range newEntries {
				if e.Host == "" {
					continue
				}
				if domainFilter != "" && e.Host != domainFilter {
					continue
				}

				data, _ := json.Marshal(e)
				fmt.Fprintf(w, "data: %s\n\n", data)
			}
			flusher.Flush()
		}
	}
}

// jsonResponse writes data as application/json with an implicit 200
// status (no WriteHeader call), preserving the legacy semantic that
// allows callers to precede it with their own w.WriteHeader(2xx).
// Refs: refactor.md A10.
func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains; preload")
	jsonEncode(w, data)
}

// jsonError writes a JSON error response, delegating to respond.Error.
// 5xx responses are logged at error level (with X-Request-ID when
// present) via the respond package's registered logger. Refs:
// refactor.md A10, O6.

func jsonError(w http.ResponseWriter, msg string, code int) {
	respond.Error(w, code, msg)
}

// isDeployWebhookPath reports whether a path is an app's inbound deploy
// webhook. Kept next to the middleware that exempts it and matched the same
// way authmw exempts it from auth and CSRF.
func isDeployWebhookPath(path string) bool {
	return strings.HasPrefix(path, "/api/v1/apps/") && strings.HasSuffix(path, "/webhook")
}

// requireJSONMiddleware enforces Content-Type: application/json for mutation
// endpoints (POST/PUT/PATCH). File uploads, raw SQL imports and inbound git
// webhooks are exempt.
func requireJSONMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" || r.Method == "PUT" || r.Method == "PATCH" {
			path := r.URL.Path
			// Git webhooks are exempt because we do not get to choose what
			// they send. GitHub's default webhook content type is
			// application/x-www-form-urlencoded, so requiring JSON here
			// answered every default-configured push with a 415 the operator
			// could only see in GitHub's delivery log. The handler accepts
			// both encodings; the HMAC covers the raw body either way.
			if strings.Contains(path, "/upload") || strings.Contains(path, "/import") ||
				isDeployWebhookPath(path) {
				next.ServeHTTP(w, r)
				return
			}
			ct := r.Header.Get("Content-Type")
			if !strings.HasPrefix(ct, "application/json") {
				jsonError(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// --- Domain CRUD ---

// SetOnDomainChange sets a callback invoked after domain add/update/delete.
func (s *Server) SetOnDomainChange(fn func()) { s.onDomainChange = fn }

func (s *Server) notifyDomainChange() { _ = s.notifyDomainChangeErr() }

// notifyDomainChangeErr applies a domain change and persists it, returning the
// persist error so a handler can tell the caller the change will not survive a
// restart.
func (s *Server) notifyDomainChangeErr() error {
	if s.onDomainChange != nil {
		s.onDomainChange()
	}
	s.dropPreviewsOfRemovedDomains()
	// Persist config to disk so changes survive restart.
	if err := s.persistConfig(); err != nil {
		s.logger.Error("failed to persist config after domain change", "error", err)
		return err
	}
	return nil
}

// persistConfig writes the global config to the main YAML file and each domain
// to its own file in domains.d/. Main config never contains domain definitions.
func (s *Server) persistConfig() error {
	if s.configPath == "" {
		return nil
	}

	// Serialize the whole persist operation. Without this, two concurrent
	// domain writes could interleave their temp-file + rename steps and leave a
	// corrupt main config or domain file on disk.
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.configMu.RLock()
	cfg := *s.config
	domains := make([]config.Domain, len(s.config.Domains))
	copy(domains, s.config.Domains)
	s.configMu.RUnlock()

	// 1. Write main config WITHOUT domains (global settings only)
	mainCfg := cfg
	mainCfg.Domains = nil
	if mainCfg.DomainsDir == "" {
		mainCfg.DomainsDir = "domains.d"
	}

	mainData, err := yaml.Marshal(&mainCfg)
	if err != nil {
		s.logger.Error("failed to marshal config", "error", err)
		return fmt.Errorf("marshal config: %w", err)
	}
	// Keep the ${VAR} references the operator wrote instead of the secrets
	// they expanded to on load.
	if prev, rerr := os.ReadFile(s.configPath); rerr == nil {
		mainData = config.PreserveEnvReferences(prev, mainData)
	}
	// Crash-safe write: unique temp file + fsync + rename.
	if err := atomicWriteFile(s.configPath, mainData, 0600); err != nil {
		s.logger.Error("failed to persist config", "path", s.configPath, "error", err)
		return fmt.Errorf("persist config: %w", err)
	}

	// 2. Write each domain to its own file in domains.d/
	domainsDir := mainCfg.DomainsDir
	if !filepath.IsAbs(domainsDir) {
		domainsDir = filepath.Join(filepath.Dir(s.configPath), domainsDir)
	}
	if err := os.MkdirAll(domainsDir, 0755); err != nil {
		s.logger.Error("failed to create domains dir", "path", domainsDir, "error", err)
		return fmt.Errorf("create domains dir: %w", err)
	}

	// A domain that already lives in a file of its own under another name
	// (site1.yaml, a .yml file) is saved there. Writing <host>.yaml as well
	// defined the host twice and the next start refused the configuration.
	// The same goes for a domain defined in a file the main config pulls in
	// with `include:`: it is in memory like the others, and a copy under
	// domains.d would define the host twice. A single-domain include file is
	// rewritten in place; one entry of an included list file is replaced in
	// that file.
	existing := scanDomainSources(domainsDir, filepath.Dir(s.configPath), cfg.Include)
	ownFile := make(map[string]string)
	type listEntry struct {
		path      string
		idx, want int
	}
	includedEntry := make(map[string]listEntry)
	for _, f := range existing {
		if len(f.hosts) == 1 {
			if _, dup := ownFile[strings.ToLower(f.hosts[0])]; !dup {
				ownFile[strings.ToLower(f.hosts[0])] = f.path
			}
		} else if f.include {
			for i, h := range f.hosts {
				if _, dup := includedEntry[strings.ToLower(h)]; !dup {
					includedEntry[strings.ToLower(h)] = listEntry{path: f.path, idx: i, want: len(f.hosts)}
				}
			}
		}
	}

	// A raw-editor rename leaves new.example in old.example.yaml. Once another
	// domain is called old.example that file is its own, and both were written
	// to it: the later one won and the other was gone after a restart. Move the
	// first out to its <host>.yaml, with the ${VAR} references it had (F73151).
	defaultOf := make(map[string]string, len(domains))
	for _, d := range domains {
		defaultOf[filepath.Join(domainsDir, filepath.Base(strings.ReplaceAll(d.Host, ":", "_"))+".yaml")] = d.Host
	}
	movedPrev := make(map[string][]byte)
	for host, path := range ownFile {
		if owner, ok := defaultOf[path]; ok && !strings.EqualFold(host, owner) {
			movedPrev[host], _ = os.ReadFile(path)
			delete(ownFile, host)
		}
	}

	// Track which files should exist
	activeFiles := make(map[string]bool)
	written := make(map[string]bool)
	live := make(map[string]bool, len(domains))
	var firstErr error
	for _, d := range domains {
		if e, ok := includedEntry[strings.ToLower(d.Host)]; ok {
			written[e.path] = true
			live[strings.ToLower(d.Host)] = true
			if err := replaceDomainInListFile(e.path, e.idx, e.want, d); err != nil {
				s.logger.Error("failed to write included domain", "path", e.path, "domain", d.Host, "error", err)
				if firstErr == nil {
					firstErr = fmt.Errorf("write domain %s: %w", d.Host, err)
				}
			}
			continue
		}
		clean := strings.ReplaceAll(d.Host, ":", "_")
		clean = filepath.Base(clean)
		fname := clean + ".yaml"
		fpath := filepath.Join(domainsDir, fname)
		if p, ok := ownFile[strings.ToLower(d.Host)]; ok {
			fpath = p
		}
		activeFiles[fname] = true
		written[fpath] = true
		live[strings.ToLower(d.Host)] = true

		domData, err := yaml.Marshal(&d)
		if err != nil {
			s.logger.Error("failed to marshal domain", "domain", d.Host, "error", err)
			if firstErr == nil {
				firstErr = fmt.Errorf("marshal domain %s: %w", d.Host, err)
			}
			continue
		}
		if prev := movedPrev[strings.ToLower(d.Host)]; prev != nil {
			domData = config.PreserveEnvReferences(prev, domData)
		} else if prev, rerr := os.ReadFile(fpath); rerr == nil {
			domData = config.PreserveEnvReferences(prev, domData)
		}
		if err := atomicWriteFile(fpath, domData, 0600); err != nil {
			s.logger.Error("failed to write domain file", "path", fpath, "error", err)
			if firstErr == nil {
				firstErr = fmt.Errorf("write domain %s: %w", d.Host, err)
			}
		}
	}

	// 3. Orphan cleanup REMOVED in v0.5.6. Previously this step deleted any
	// .yaml file in domains.d/ that didn't match a domain currently in memory.
	// That was catastrophic when the in-memory state was incomplete for any
	// reason — load validation skipped a file, fresh install seeded an empty
	// uwas.yaml before old domain files migrated, a transient bug zeroed
	// s.config.Domains — and the very next persistConfig call (which fires
	// on settings changes, PHP auto-assign, anything) would silently wipe
	// every domain file on disk. Domain files now only get removed by the
	// explicit delete handler via removeDomainFile(); persistConfig only
	// WRITES, never destroys.
	_ = activeFiles // kept above so future "soft cleanup" features can use it
	if firstErr == nil {
		s.supersedeDomainFiles(existing, written, live)
	}
	return firstErr
}

// --- Logs ring buffer ---

// RecordLog appends a log entry to the ring buffer. Safe for concurrent use:
// logMu serializes the lazy init so concurrent first requests cannot each
// build a private buffer (silently dropping entries) or publish it without
// a sync edge for the readers in handleLogs/handleSSELogs.
func (s *Server) RecordLog(e LogEntry) {
	e = e.clipped()
	s.logMu.Lock()
	if s.logBuf == nil {
		s.logBuf = newRingBuffer[LogEntry](maxLogEntries)
	}
	s.logBuf.Append(e)
	s.logMu.Unlock()
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	const returnLimit = 100

	s.logMu.RLock()
	buf := s.logBuf
	s.logMu.RUnlock()
	if buf == nil {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("[]\n"))
		return
	}

	all := buf.Snapshot()
	if len(all) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("[]\n"))
		return
	}
	if len(all) > returnLimit {
		all = all[len(all)-returnLimit:]
	}
	jsonResponse(w, all)
}

// --- Unknown domains ---

// SetUnknownHostTracker sets the unknown host tracker for the API.
func (s *Server) SetUnknownHostTracker(t *router.UnknownHostTracker) { s.unknownHT = t }

// --- Config path for raw YAML editor ---

// SetConfigPath stores the main config file path so the raw YAML endpoints
// can read/write the file.
func (s *Server) SetConfigPath(path string) {
	s.configPath = path
	if err := s.loadCloudflareState(); err != nil {
		s.logger.Error("cloudflare state load failed", "error", err.Error(), "path", path)
	}
	// The audit log lives next to the config file, so its path is only known
	// now — New() ran loadAuditLog() with an empty configPath and loaded
	// nothing. Without this, the on-disk history is never replayed into the
	// ring buffer and the panel shows an empty audit log after every restart,
	// even though entries are still being written to disk.
	if err := s.loadAuditLog(); err != nil {
		s.logger.Warn("audit log restore failed", "error", err.Error(), "path", path)
	}
}

// --- Raw YAML config editor ---

func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		var i int
		if _, err := fmt.Sscanf(n, "%d", &i); err != nil {
			return 0
		}
		return i
	}
	return 0
}

func parseDur(s string) config.Duration {
	d, _ := time.ParseDuration(s)
	return config.Duration{Duration: d}
}

// humanDuration formats a duration as "2d 5h 30m 12s" (no nanoseconds).
func humanDuration(d time.Duration) string {
	if d < time.Second {
		return "0s"
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	secs := int(d.Seconds()) % 60
	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%dd", days))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%dh", hours))
	}
	if mins > 0 {
		parts = append(parts, fmt.Sprintf("%dm", mins))
	}
	if secs > 0 || len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("%ds", secs))
	}
	return strings.Join(parts, " ")
}

func byteSizeStr(b config.ByteSize) string {
	v, _ := b.MarshalYAML()
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%d", int64(b))
}

func parseBS(s string) config.ByteSize {
	// Reuse YAML unmarshal logic by creating a temporary wrapper.
	var b config.ByteSize
	data := []byte(fmt.Sprintf("val: %s", s))
	var tmp struct {
		Val config.ByteSize `yaml:"val"`
	}
	if err := yaml.Unmarshal(data, &tmp); err == nil {
		b = tmp.Val
	}
	return b
}

// --- Core wiring setters (managers injected by server.Start) ---

// SetAuthManager sets the auth manager for multi-user authentication. The
// store is mutex-guarded so later swaps (settings flow) cannot race the
// per-request readers.
func (s *Server) SetAuthManager(m AuthManager) { s.setAuthMgr(m) }

// getAuthMgr returns the auth manager under authMu.RLock. Every read of
// s.authMgr outside ensureAuthManagerFromConfig/SetAuthManager must go
// through this helper — the manager is initialized lazily on the public
// bootstrap path, so a plain field read races that write.
func (s *Server) getAuthMgr() AuthManager {
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	return s.authMgr
}

func (s *Server) setAuthMgr(m AuthManager) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	s.authMgr = m
}

// SetWebhookManager sets the webhook manager for event delivery.
func (s *Server) SetWebhookManager(m *webhook.Manager) { s.webhookMgr = m }

// SetAppsManager sets the standalone apps supervisor.
func (s *Server) SetAppsManager(m *apps.Manager) { s.appsMgr = m }

// SetDeployManager sets the deployment manager.
func (s *Server) SetDeployManager(m *deploy.Manager) { s.deployMgr = m }

// parsePagination reads limit/offset from query parameters.
// Defaults: limit=50, offset=0. Max limit=500.
func parsePagination(r *http.Request) (limit, offset int) {
	limit = 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 500 {
		limit = 500
	}
	offset = 0
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	return
}

// paginateSlice returns a paginated slice and the total count.
func paginateSlice[T any](items []T, limit, offset int) ([]T, int) {
	total := len(items)
	if offset >= total {
		return []T{}, total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return items[offset:end], total
}
