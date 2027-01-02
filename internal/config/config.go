package config

// Config is the root configuration object. Sub-feature struct types live in
// per-feature files in this package (see admin.go, acme.go, backup.go,
// cache.go, domain.go, proxy.go, security.go, types.go).
type Config struct {
	Global     GlobalConfig `yaml:"global"`
	Domains    []Domain     `yaml:"domains"`
	Include    []string     `yaml:"include"`     // glob patterns: ["domains.d/*.yaml"]
	DomainsDir string       `yaml:"domains_dir"` // directory of per-domain YAML files

	// Warnings lists what Load noticed and could not act on: a key the schema
	// does not have (a misspelt setting is otherwise dropped without a word)
	// and a domains.d file that names no host. Never read from or written to
	// YAML; the server logs it at startup and on every reload (F13504).
	Warnings []string `yaml:"-" json:"-"`
}

// GlobalConfig is the server-wide configuration: listeners, log shape, ACME
// account, cache + backup defaults, admin API, alerting fan-out.
type GlobalConfig struct {
	WorkerCount    string `yaml:"worker_count"`
	MaxConnections int    `yaml:"max_connections"`
	HTTPListen     string `yaml:"http_listen"`
	HTTPSListen    string `yaml:"https_listen"`
	SFTPListen     string `yaml:"sftp_listen"` // e.g. ":2222", empty = disabled
	HTTP3Enabled   bool   `yaml:"http3"`
	PIDFile        string `yaml:"pid_file"`
	WebRoot        string `yaml:"web_root"`
	LogLevel       string `yaml:"log_level"`
	// AccessLog controls the per-request line the main log emits. It is
	// separate from a domain's access_log, which writes its own file.
	AccessLog      GlobalAccessLog  `yaml:"access_log,omitempty" json:"access_log,omitempty"`
	LogFormat      string           `yaml:"log_format"`
	TrustedProxies []string         `yaml:"trusted_proxies"`
	Timeouts       TimeoutConfig    `yaml:"timeouts"`
	RateLimit      RateLimitConfig  `yaml:"rate_limit,omitempty"`
	Admin          AdminConfig      `yaml:"admin"`
	Audit          AuditConfig      `yaml:"audit"`
	MCP            MCPConfig        `yaml:"mcp"`
	ACME           ACMEConfig       `yaml:"acme"`
	Cache          CacheConfig      `yaml:"cache"`
	StaticCache    StaticFileCache  `yaml:"static_cache,omitempty" json:"static_cache,omitempty"`
	Alerting       AlertingConfig   `yaml:"alerting"`
	Backup         BackupConfig     `yaml:"backup"`
	Cloudflare     CloudflareConfig `yaml:"cloudflare,omitempty"`
	Webhooks       []WebhookConfig  `yaml:"webhooks"`
	Users          UsersConfig      `yaml:"users"`
	ProxyProtocol  bool             `yaml:"proxy_protocol"` // enable PROXY protocol v1/v2 on listeners
	AutoBlock      AutoBlockConfig  `yaml:"autoblock,omitempty" json:"autoblock,omitempty"`
	Watchdog       WatchdogConfig   `yaml:"watchdog,omitempty" json:"watchdog,omitempty"`
	GeoIP          GeoLookupConfig  `yaml:"geoip,omitempty" json:"geoip,omitempty"`

	// BlockEmptyUserAgent answers 403 to requests without a User-Agent. Off by
	// default: payment callbacks and other services often send none (F73780).
	BlockEmptyUserAgent bool `yaml:"block_empty_user_agent,omitempty" json:"block_empty_user_agent,omitempty"`
}

// CloudflareConfig stores origin-protection settings shared by all domains.
// Per-domain enforcement is controlled by Domain.Security.CloudflareOnly.
type CloudflareConfig struct {
	IPRanges   []string `yaml:"ip_ranges,omitempty" json:"ip_ranges,omitempty"`
	LastSynced string   `yaml:"last_synced,omitempty" json:"last_synced,omitempty"`
}

// TimeoutConfig holds HTTP server timeout knobs.
type TimeoutConfig struct {
	Read           Duration `yaml:"read"`
	ReadHeader     Duration `yaml:"read_header"`
	Write          Duration `yaml:"write"`
	Idle           Duration `yaml:"idle"`
	ShutdownGrace  Duration `yaml:"shutdown_grace"`
	MaxHeaderBytes int      `yaml:"max_header_bytes"`
}

// AlertingConfig fans out operational alerts to one or more channels.
type AlertingConfig struct {
	Enabled        bool   `yaml:"enabled"`
	WebhookURL     string `yaml:"webhook_url"`
	SlackURL       string `yaml:"slack_url"`
	TelegramToken  string `yaml:"telegram_token"`
	TelegramChatID string `yaml:"telegram_chat_id"`
	EmailSMTP      string `yaml:"email_smtp"`
	EmailFrom      string `yaml:"email_from"`
	EmailTo        string `yaml:"email_to"`
	// EmailUser and EmailPassword sign in to the SMTP server; without a user
	// name the message is handed over without signing in.
	EmailUser     string `yaml:"email_user,omitempty"`
	EmailPassword string `yaml:"email_password,omitempty"`
}

// WebhookConfig is a single registered outbound webhook subscription.
type WebhookConfig struct {
	URL     string            `yaml:"url" json:"url"`
	Events  []string          `yaml:"events" json:"events"`   // empty = all events
	Headers map[string]string `yaml:"headers" json:"headers"` // custom headers
	Secret  string            `yaml:"secret" json:"secret"`   // for HMAC signature
	Retry   int               `yaml:"retry" json:"retry"`     // max retries, default 3
	Timeout Duration          `yaml:"timeout" json:"timeout"` // default 30s
	Enabled bool              `yaml:"enabled" json:"enabled"`
}

// UsersConfig controls the multi-user RBAC subsystem.
type UsersConfig struct {
	Enabled       bool `yaml:"enabled"`        // Enable multi-user mode
	AllowReseller bool `yaml:"allow_reseller"` // Allow reseller role
	SessionTTL    int  `yaml:"session_ttl"`    // Session TTL in hours (default 24)

	// AllowLegacyPlaintextAPIKey enables the v0.1 plaintext-comparison
	// fallback for users whose stored APIKey has not yet been rehashed
	// to APIKeyHash. Defaults to false from v0.5; legacy users must
	// rotate via RegenerateAPIKey before this flag can stay off.
	// Removed in a future release. Refs: refactor.md A16.
	AllowLegacyPlaintextAPIKey bool `yaml:"allow_legacy_plaintext_api_key"`
}

// GlobalAccessLog controls the request line written to the main log.
//
// The access-log middleware wrote one Info line per request unconditionally,
// and the only way to stop it was to lower global.log_level — which also
// silenced startup, reload, certificate and process events, and silenced
// failed requests along with successful ones.
type GlobalAccessLog struct {
	// Enabled is a pointer so an absent block is distinguishable from an
	// explicit false. Absent means on: that is what has always happened, and
	// a config that never mentions it must not lose its request log.
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
}

// RequestLogEnabled reports whether the main log should carry request lines.
func (g GlobalAccessLog) RequestLogEnabled() bool {
	return g.Enabled == nil || *g.Enabled
}
