// Package settings provides admin API handlers for global server settings,
// notification preferences, white-label branding, 2FA recovery codes,
// config export/import, and the raw YAML config editor.
package settings

import (
	"bytes"
	crand "crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/notify"
	"golang.org/x/net/http/httpguts"
	"gopkg.in/yaml.v3"
)

// Deps is the interface the sub-package needs from the admin Server.
type Deps interface {
	// Auth
	RequireAdmin(w http.ResponseWriter, r *http.Request) bool
	RequirePin(w http.ResponseWriter, r *http.Request) bool
	// TOTP step-up for MFA lifecycle endpoints under the /2fa/ middleware exemption
	GetTOTPSecret() string
	ValidateTOTPCode(code string) bool
	// RecordAuthFailure counts a failed second-factor attempt toward the
	// request IP's throttle (these routes bypass the middleware's TOTP gate).
	RecordAuthFailure(r *http.Request)
	// Audit
	RecordAudit(r *http.Request, action, detail string, success bool)
	// Logging
	LogError(msg string, args ...any)
	// Config access
	ConfigPtr() *config.Config
	LockConfig()
	UnlockConfig()
	RLockConfig()
	RUnlockConfig()
	PersistConfig() error
	ConfigPath() string
	// Auth manager init
	EnsureAuthManagerFromConfig()
	// Atomic file write
	AtomicWriteFile(path string, data []byte, perm os.FileMode) error
	// Persist serialization mutex
	LockPersist()
	UnlockPersist()
	// Reload
	Reload() error
	// Config parsing helpers
	ToInt(v any) int
	ParseDur(s string) config.Duration
	ByteSizeStr(b config.ByteSize) string
	ParseBS(s string) config.ByteSize
}

// Handler holds settings admin API handlers.
type Handler struct {
	deps Deps
}

// New creates a settings Handler.
func New(deps Deps) *Handler {
	return &Handler{deps: deps}
}

func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// ── Notifications ──

// sendNotification delivers a test message (test seam).
var sendNotification = notify.Send

func (h *Handler) NotifyTest(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var ch notify.Channel
	err := json.NewDecoder(r.Body).Decode(&ch)
	if err != nil && err != io.EOF {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	ch.Enabled = true
	channels := []notify.Channel{ch}
	if err == io.EOF { // no body: the panel's button tests what is configured (F73014)
		h.deps.RLockConfig()
		channels = configuredChannels(h.deps.ConfigPtr().Global.Alerting)
		h.deps.RUnlockConfig()
		if len(channels) == 0 {
			jsonError(w, "no notification channel is configured", http.StatusBadRequest)
			return
		}
	}
	msg := notify.Message{
		Level: "info", Title: "UWAS Test Notification",
		Body: "This is a test notification from your UWAS server.", Source: "uwas_test",
	}
	var failed []string
	code := http.StatusBadRequest // the channel is wrong, not the server
	for _, ch := range channels {
		err := sendNotification(ch, msg)
		if err == nil {
			continue
		}
		if !errors.Is(err, notify.ErrInvalidConfig) {
			code = http.StatusInternalServerError
		}
		text := err.Error()
		if len(channels) > 1 {
			text = ch.Type + ": " + text
		}
		failed = append(failed, text)
	}
	if len(failed) > 0 {
		jsonError(w, "send failed: "+strings.Join(failed, "; "), code)
		return
	}
	jsonResponse(w, map[string]string{"status": "sent"})
}

// configuredChannels returns the channels alerts go to: the alert webhook and
// the ones the server's alertChannels builds from the same block.
func configuredChannels(cfg config.AlertingConfig) []notify.Channel {
	var out []notify.Channel
	add := func(typ string, conf map[string]string) {
		out = append(out, notify.Channel{Type: typ, Enabled: true, Config: conf})
	}
	if cfg.WebhookURL != "" {
		add("webhook", map[string]string{"url": cfg.WebhookURL})
	}
	if cfg.SlackURL != "" {
		add("slack", map[string]string{"webhook_url": cfg.SlackURL})
	}
	if cfg.TelegramToken != "" && cfg.TelegramChatID != "" {
		add("telegram", map[string]string{"bot_token": cfg.TelegramToken, "chat_id": cfg.TelegramChatID})
	}
	if cfg.EmailSMTP != "" && cfg.EmailTo != "" {
		host, port, err := net.SplitHostPort(cfg.EmailSMTP)
		if err != nil {
			host, port = cfg.EmailSMTP, "587"
		}
		conf := map[string]string{"smtp_host": host, "smtp_port": port, "from": cfg.EmailFrom, "to": cfg.EmailTo}
		if cfg.EmailUser != "" {
			conf["smtp_user"], conf["smtp_pass"] = cfg.EmailUser, cfg.EmailPassword
		}
		add("email", conf)
	}
	return out
}

// ── 2FA Recovery Codes ──

func hashRecoveryCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// HashRecoveryCode is the exported version for backward-compat wrappers.
func HashRecoveryCode(code string) string { return hashRecoveryCode(code) }

// normalizeRecoveryCode undoes what copying or typing a code from paper adds:
// spaces, dashes between groups and capitals. Codes are lower-case hex (F73225).
func normalizeRecoveryCode(code string) string {
	return strings.ToLower(strings.ReplaceAll(strings.Join(strings.Fields(code), ""), "-", ""))
}

func (h *Handler) GenRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	// Middleware exempts /api/v1/auth/2fa/* from X-TOTP-Code; require step-up here
	// when TOTP is enabled so a first-factor-only session cannot rotate backup codes.
	if secret := h.deps.GetTOTPSecret(); secret != "" {
		code := r.Header.Get("X-TOTP-Code")
		if code == "" {
			var body struct {
				Code string `json:"code"`
			}
			// Body is optional; ignore decode errors and fall through to reject.
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
			code = body.Code
		}
		if code == "" || !h.deps.ValidateTOTPCode(code) {
			if code != "" {
				h.deps.RecordAuthFailure(r)
			}
			w.Header().Set("X-2FA-Required", "true")
			jsonError(w, "2fa_required", http.StatusForbidden)
			return
		}
	}
	codes := make([]string, 8)
	hashed := make([]string, 8)
	for i := range codes {
		b := make([]byte, 8)
		if _, err := crand.Read(b); err != nil {
			jsonError(w, "entropy failure", http.StatusInternalServerError)
			return
		}
		codes[i] = fmt.Sprintf("%x", b)
		hashed[i] = hashRecoveryCode(codes[i])
	}
	h.deps.LockConfig()
	prevCodes := h.deps.ConfigPtr().Global.Admin.RecoveryCodes
	h.deps.ConfigPtr().Global.Admin.RecoveryCodes = hashed
	h.deps.UnlockConfig()
	if err := h.deps.PersistConfig(); err != nil {
		// The caller never sees the new codes; keep the old ones usable.
		h.deps.LockConfig()
		h.deps.ConfigPtr().Global.Admin.RecoveryCodes = prevCodes
		h.deps.UnlockConfig()
		h.deps.RecordAudit(r, "2fa.recovery_codes.generated", err.Error(), false)
		jsonError(w, "failed to persist recovery codes", http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "2fa.recovery_codes.generated", "", true)
	jsonResponse(w, map[string]any{"codes": codes, "count": len(codes)})
}

func (h *Handler) UseRecoveryCode(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	sum := hashRecoveryCode(normalizeRecoveryCode(req.Code))
	h.deps.LockConfig()
	found := false
	codes := h.deps.ConfigPtr().Global.Admin.RecoveryCodes
	prevTOTP := h.deps.ConfigPtr().Global.Admin.TOTPSecret
	for i, c := range codes {
		if subtle.ConstantTimeCompare([]byte(c), []byte(sum)) == 1 {
			// Build a new slice: persistConfig marshals a snapshot of the old
			// slice header after RUnlock, so splicing in place would rewrite it.
			remaining := make([]string, 0, len(codes)-1)
			remaining = append(remaining, codes[:i]...)
			h.deps.ConfigPtr().Global.Admin.RecoveryCodes = append(remaining, codes[i+1:]...)
			found = true
			break
		}
	}
	if found {
		// Successful recovery must clear TOTP so the operator can regain panel
		// access and re-enroll (disable still requires a live authenticator code).
		h.deps.ConfigPtr().Global.Admin.TOTPSecret = ""
	}
	h.deps.UnlockConfig()
	if !found {
		h.deps.RecordAuthFailure(r)
		jsonError(w, "invalid recovery code", http.StatusUnauthorized)
		return
	}
	if err := h.deps.PersistConfig(); err != nil {
		// Undo the in-memory change so the live config matches the disk:
		// the code stays valid and TOTP stays required.
		h.deps.LockConfig()
		h.deps.ConfigPtr().Global.Admin.RecoveryCodes = codes
		h.deps.ConfigPtr().Global.Admin.TOTPSecret = prevTOTP
		h.deps.UnlockConfig()
		h.deps.RecordAudit(r, "2fa.recovery_code.used", err.Error(), false)
		jsonError(w, "failed to persist recovery code change", http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "2fa.recovery_code.used", "TOTP cleared", true)
	jsonResponse(w, map[string]string{"status": "ok", "2fa": "disabled"})
}

// ── Notification Preferences ──

func (h *Handler) NotifyPrefsGet(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	h.deps.RLockConfig()
	alerting := h.deps.ConfigPtr().Global.Alerting
	webhooks := make([]config.WebhookConfig, len(h.deps.ConfigPtr().Global.Webhooks))
	copy(webhooks, h.deps.ConfigPtr().Global.Webhooks)
	h.deps.RUnlockConfig()
	// Mask secrets like SettingsGet and the webhook list do; NotifyPrefsPut
	// restores masked values from the live config.
	alerting.WebhookURL = maskSecret(alerting.WebhookURL)
	alerting.SlackURL = maskSecret(alerting.SlackURL)
	alerting.TelegramToken = maskSecret(alerting.TelegramToken)
	alerting.EmailPassword = maskSecret(alerting.EmailPassword)
	for i := range webhooks {
		webhooks[i].Secret = maskSecret(webhooks[i].Secret)
		webhooks[i].Headers = MaskWebhookHeaders(webhooks[i].Headers)
	}
	jsonResponse(w, map[string]any{
		"alerting": alerting,
		"webhooks": webhooks,
	})
}

func (h *Handler) NotifyPrefsPut(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Alerting *config.AlertingConfig `json:"alerting"`
		Webhooks []config.WebhookConfig `json:"webhooks"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	// Same limits as the webhook create endpoint: a negative timeout puts the
	// delivery dialer's deadline in the past, so every delivery would fail.
	for _, wh := range req.Webhooks {
		if wh.Retry < 0 {
			jsonError(w, "retry must not be negative", http.StatusBadRequest)
			return
		}
		if wh.Timeout.Duration < 0 {
			jsonError(w, "timeout must not be negative", http.StatusBadRequest)
			return
		}
		// An event name nothing is ever fired under never matches (F13802).
		if err := config.ValidateWebhookEvents(wh.Events); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		// A URL or header delivery can never send is refused as the create
		// endpoint refuses it, not saved as a dead webhook (F65300).
		if !strings.HasPrefix(wh.URL, "http://") && !strings.HasPrefix(wh.URL, "https://") {
			jsonError(w, "webhook URL must start with http:// or https://", http.StatusBadRequest)
			return
		}
		seenHeaders := make(map[string]bool, len(wh.Headers))
		for k, v := range wh.Headers {
			if strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
				jsonError(w, "header keys and values must not contain CR or LF", http.StatusBadRequest)
				return
			}
			// As the create endpoint (F70600/F70601): net/http refuses to send
			// a name that is not an HTTP token or a value with any other
			// control character, so every delivery would fail (F70800); names
			// equal but for case collapse into one header, so one value would
			// never be sent (F70801).
			if !httpguts.ValidHeaderFieldName(k) || !httpguts.ValidHeaderFieldValue(v) {
				jsonError(w, fmt.Sprintf("header %q is not a valid HTTP header name/value", k), http.StatusBadRequest)
				return
			}
			ck := http.CanonicalHeaderKey(k)
			if seenHeaders[ck] {
				jsonError(w, fmt.Sprintf("header %q is given more than once (names are case-insensitive)", ck), http.StatusBadRequest)
				return
			}
			seenHeaders[ck] = true
		}
	}
	// An omitted (or null) field leaves that part of the config unchanged;
	// send "webhooks": [] to remove every webhook.
	h.deps.LockConfig()
	g := &h.deps.ConfigPtr().Global
	prevAlerting := g.Alerting
	prevWebhooks := append([]config.WebhookConfig(nil), g.Webhooks...)
	alertingChanged := req.Alerting != nil
	webhooksChanged := req.Webhooks != nil
	if req.Webhooks != nil {
		// Masked secrets (as returned by NotifyPrefsGet) are restored from the
		// live webhook with the same URL: the n-th submitted entry for a URL
		// maps to the n-th live entry for it. A masked secret with no such
		// webhook cannot be restored and is rejected.
		seen := map[string]int{}
		claimed := map[int]bool{}
		for i := range req.Webhooks {
			n := seen[req.Webhooks[i].URL]
			seen[req.Webhooks[i].URL]++
			// The mask carries the secret's last four characters: prefer the
			// live webhook it came from. By ordinal alone, dropping or
			// reordering one of two webhooks sharing a URL gave the kept one
			// its neighbour's secret (F65501) and, as the masked headers were
			// still mapped by ordinal, its neighbour's header values (F65901).
			src := -1
			if isMaskedSecretValue(req.Webhooks[i].Secret) {
				mask := strings.TrimSpace(req.Webhooks[i].Secret)
				for j, old := range g.Webhooks {
					if old.URL == req.Webhooks[i].URL && !claimed[j] && maskSecret(old.Secret) == mask {
						claimed[j] = true
						src = j
						break
					}
				}
			}
			if err := restoreMaskedHeaders(&req.Webhooks[i], g.Webhooks, n, src); err != nil {
				h.deps.UnlockConfig()
				jsonError(w, err.Error(), http.StatusBadRequest)
				return
			}
			if !isMaskedSecretValue(req.Webhooks[i].Secret) {
				continue
			}
			restored := false
			if src >= 0 {
				req.Webhooks[i].Secret = g.Webhooks[src].Secret
				restored = true
			}
			for _, old := range g.Webhooks {
				if restored || old.URL != req.Webhooks[i].URL {
					continue
				}
				if n == 0 {
					req.Webhooks[i].Secret = old.Secret
					restored = true
					break
				}
				n--
			}
			if !restored {
				h.deps.UnlockConfig()
				jsonError(w, "masked secret for unknown webhook: "+req.Webhooks[i].URL, http.StatusBadRequest)
				return
			}
		}
	}
	if req.Alerting != nil {
		if isMaskedSecretValue(req.Alerting.WebhookURL) {
			req.Alerting.WebhookURL = g.Alerting.WebhookURL
		}
		if isMaskedSecretValue(req.Alerting.SlackURL) {
			req.Alerting.SlackURL = g.Alerting.SlackURL
		}
		if isMaskedSecretValue(req.Alerting.TelegramToken) {
			req.Alerting.TelegramToken = g.Alerting.TelegramToken
		}
		if isMaskedSecretValue(req.Alerting.EmailPassword) {
			req.Alerting.EmailPassword = g.Alerting.EmailPassword
		}
		g.Alerting = *req.Alerting
	}
	if req.Webhooks != nil {
		g.Webhooks = req.Webhooks
	}
	appliedAlerting, appliedWebhooks := g.Alerting, g.Webhooks
	h.deps.UnlockConfig()
	if err := h.deps.PersistConfig(); err != nil {
		// A failed save must not leave settings active only until restart while
		// telling the caller they were rejected. A field another request changed
		// meanwhile is left alone: restoring it wiped that request's change,
		// which its own later save then dropped from disk too (F65500).
		h.deps.LockConfig()
		if alertingChanged && reflect.DeepEqual(h.deps.ConfigPtr().Global.Alerting, appliedAlerting) {
			h.deps.ConfigPtr().Global.Alerting = prevAlerting
		}
		if webhooksChanged && reflect.DeepEqual(h.deps.ConfigPtr().Global.Webhooks, appliedWebhooks) {
			h.deps.ConfigPtr().Global.Webhooks = prevWebhooks
		}
		h.deps.UnlockConfig()
		h.deps.RecordAudit(r, "settings.notifications", err.Error(), false)
		jsonError(w, "failed to persist settings", http.StatusInternalServerError)
		return
	}
	// The live webhook manager keeps its own copy of the webhook list. Publish
	// only after persistence succeeds so a rejected update never goes live.
	if webhooksChanged {
		if n, ok := h.deps.(interface{ WebhooksChanged() }); ok {
			n.WebhooksChanged()
		}
	}
	h.deps.RecordAudit(r, "settings.notifications", "updated", true)
	jsonResponse(w, map[string]string{"status": "saved"})
}

// ── White-Label Branding ──

func (h *Handler) BrandingGet(w http.ResponseWriter, r *http.Request) {
	h.deps.RLockConfig()
	branding := h.deps.ConfigPtr().Global.Admin.Branding
	h.deps.RUnlockConfig()
	jsonResponse(w, branding)
}

func (h *Handler) BrandingPut(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var branding config.BrandingConfig
	if err := json.NewDecoder(r.Body).Decode(&branding); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	h.deps.LockConfig()
	prevBranding := h.deps.ConfigPtr().Global.Admin.Branding
	h.deps.ConfigPtr().Global.Admin.Branding = branding
	h.deps.UnlockConfig()
	if err := h.deps.PersistConfig(); err != nil {
		// A rejected save must not stay live until restart (F64201). Leave a
		// newer value another request stored meanwhile alone.
		h.deps.LockConfig()
		if h.deps.ConfigPtr().Global.Admin.Branding == branding {
			h.deps.ConfigPtr().Global.Admin.Branding = prevBranding
		}
		h.deps.UnlockConfig()
		h.deps.RecordAudit(r, "settings.branding", err.Error(), false)
		jsonError(w, "failed to persist settings", http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "settings.branding", "updated", true)
	jsonResponse(w, map[string]string{"status": "saved"})
}

// ── Config Export ──

func (h *Handler) ConfigExport(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	h.deps.RLockConfig()
	export := *h.deps.ConfigPtr()

	export.Global.Admin.APIKey = ""
	export.Global.Admin.PinCode = ""
	export.Global.Admin.TOTPSecret = ""
	export.Global.Admin.TLSKey = ""
	export.Global.Admin.RecoveryCodes = nil
	export.Global.Admin.OAuth.GoogleSecret = ""
	export.Global.Admin.OAuth.GitHubSecret = ""
	export.Global.ACME.DNSCredentials = nil
	export.Global.Cache.PurgeKey = ""
	export.Global.Cache.Redis.Password = ""
	export.Global.Alerting.WebhookURL = ""
	export.Global.Alerting.SlackURL = ""
	export.Global.Alerting.TelegramToken = ""
	export.Global.Alerting.EmailPassword = ""
	export.Global.Backup.S3.AccessKey = ""
	export.Global.Backup.S3.SecretKey = ""
	export.Global.Backup.SFTP.Password = ""
	export.Global.GeoIP.APIKey = ""

	if len(export.Global.Webhooks) > 0 {
		webhooks := make([]config.WebhookConfig, len(export.Global.Webhooks))
		copy(webhooks, export.Global.Webhooks)
		for i := range webhooks {
			webhooks[i].Secret = ""
			// Slack, Discord and Teams webhook URLs carry their token in the
			// path; keep the host so the export still says where it points.
			webhooks[i].URL = redactWebhookURL(webhooks[i].URL)
			// Header values are credentials (Authorization, API keys); the
			// map is shared with the live config, so drop it on the copy.
			webhooks[i].Headers = nil
		}
		export.Global.Webhooks = webhooks
	}
	sanitized := make([]config.Domain, len(export.Domains))
	copy(sanitized, export.Domains)
	for i := range sanitized {
		sanitized[i].PHP.Env = nil
		sanitized[i].App.Env = nil
		sanitized[i].PHP.ConfigOverrides = withoutINICredentials(sanitized[i].PHP.ConfigOverrides)
		// The per-domain deploy webhook secret and the headers sent to the
		// upstream (typically Authorization) are credentials. Headers is a
		// struct copy, so clearing the map here leaves the live one alone.
		sanitized[i].WebhookSecret = ""
		sanitized[i].Headers.RequestAdd = nil
		// Upstream addresses may embed user:password@; copy before editing.
		sanitized[i].Proxy.Upstreams = append([]config.Upstream(nil), sanitized[i].Proxy.Upstreams...)
		for j := range sanitized[i].Proxy.Upstreams {
			sanitized[i].Proxy.Upstreams[j].Address = stripURLUserinfo(sanitized[i].Proxy.Upstreams[j].Address)
		}
		sanitized[i].Proxy.Canary.Upstreams = append([]config.Upstream(nil), sanitized[i].Proxy.Canary.Upstreams...)
		for j := range sanitized[i].Proxy.Canary.Upstreams {
			sanitized[i].Proxy.Canary.Upstreams[j].Address = stripURLUserinfo(sanitized[i].Proxy.Canary.Upstreams[j].Address)
		}
		sanitized[i].Proxy.Mirror.Backend = stripURLUserinfo(sanitized[i].Proxy.Mirror.Backend)
		// BasicAuth.Users is a map[string]string; copy() does a shallow copy so
		// sanitized and export share the same map. Setting it to nil here redacts
		// the exported YAML without affecting the original config in memory.
		sanitized[i].BasicAuth.Users = nil
		// Locations is a shared slice and BasicAuth a shared pointer: copy
		// both before redacting, or the live config loses its users. Not
		// every location has basic auth.
		sanitized[i].Locations = append([]config.LocationConfig(nil), sanitized[i].Locations...)
		for j := range sanitized[i].Locations {
			sanitized[i].Locations[j].ProxyPass = stripURLUserinfo(sanitized[i].Locations[j].ProxyPass)
			if ba := sanitized[i].Locations[j].BasicAuth; ba != nil {
				redacted := *ba
				redacted.Users = nil
				sanitized[i].Locations[j].BasicAuth = &redacted
			}
		}
	}
	export.Domains = sanitized
	// Unlock only after the copies: the shallow export still shares slices
	// with the live config until here.
	h.deps.RUnlockConfig()

	out, err := yaml.Marshal(&export)
	if err != nil {
		jsonError(w, "failed to marshal config: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-yaml")
	w.Header().Set("Content-Disposition", "attachment; filename=uwas.yaml")
	w.Write(out)
}

// withoutINICredentials returns a copy of the php.ini overrides without the
// directives that hold a credential (mysqli.default_pw and the like), by the
// same name rule the MCP server redacts them with. The map is shared with the
// live config, hence the copy (F73154).
func withoutINICredentials(overrides map[string]string) map[string]string {
	if overrides == nil {
		return nil
	}
	out := make(map[string]string, len(overrides))
next:
	for k, v := range overrides {
		name := strings.ToLower(k)
		for _, w := range []string{"pass", "_pw", ".pw", "secret", "token", "key"} {
			if strings.Contains(name, w) {
				continue next
			}
		}
		out[k] = v
	}
	return out
}

// stripURLUserinfo drops user:password@ from an address or URL and leaves the
// rest (scheme, host, port, path, query) as written. It works on the text so an
// address without a scheme ("10.0.0.9:8080") is returned untouched.
func stripURLUserinfo(addr string) string {
	scheme, rest := "", addr
	if i := strings.Index(addr, "://"); i >= 0 {
		scheme, rest = addr[:i+3], addr[i+3:]
	}
	authority, tail := rest, ""
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority, tail = rest[:i], rest[i:]
	}
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
	}
	return scheme + authority + tail
}

// redactWebhookURL keeps scheme and host of an outbound webhook URL and hides
// the rest, which is where the token lives. A URL without a path or query holds
// nothing to hide and is returned as it is (minus any userinfo).
func redactWebhookURL(raw string) string {
	if raw == "" {
		return ""
	}
	u := stripURLUserinfo(raw)
	i := strings.Index(u, "://")
	if i < 0 {
		return "********"
	}
	rest := u[i+3:]
	j := strings.IndexAny(rest, "/?#")
	if j < 0 || rest[j:] == "/" {
		return u
	}
	return u[:i+3] + rest[:j] + "/********"
}

// ── Raw Config Editor ──

// rawSecretKeys are the YAML keys the raw config editor shows masked and
// restores on save. token, access_key and webhook_secret are credential keys
// the DNS providers, the S3 backup and the per-domain deploy webhook read
// (F9500); the same list drives both directions so they cannot drift.
var rawSecretKeys = []string{
	"api_key", "pin_code", "totp_secret", "secret_key", "password",
	"secret_access_key", "api_token", "client_secret",
	"google_client_secret", "github_client_secret",
	"tls_key", "telegram_token", "slack_url", "purge_key", "secret",
	"token", "access_key", "access_key_id", "webhook_secret",
	// An incoming-webhook URL carries its credential in the path or query, like
	// slack_url (F9820).
	"webhook_url", "email_password",
}

func (h *Handler) ConfigRawGet(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	configPath := h.deps.ConfigPath()
	if configPath == "" {
		jsonError(w, "config path not set", http.StatusNotImplemented)
		return
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		jsonError(w, "failed to read config: "+err.Error(), http.StatusInternalServerError)
		return
	}
	content := exposeRawSecrets(string(data))
	for _, key := range rawSecretKeys {
		content = maskYAMLValue(content, key)
	}
	content = maskYAMLListValue(content, "recovery_codes")
	content = maskSecretMapValues(content)
	jsonResponse(w, map[string]string{"content": content})
}

func (h *Handler) ConfigRawPut(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	configPath := h.deps.ConfigPath()
	if configPath == "" {
		jsonError(w, "config path not set", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.deps.RecordAudit(r, "config.raw_put", "invalid JSON body", false)
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	// Restore any masked secret before parsing/writing. ConfigRawGet shows
	// secrets as "********"; without this, a save writes that mask straight over
	// the real secret. Unmask from the current on-disk file so untouched
	// secrets survive and only values the operator actually changed take effect.
	original, rerr := os.ReadFile(configPath)
	if rerr == nil {
		oldContent := exposeRawSecrets(string(original))
		for _, key := range rawSecretKeys {
			req.Content = unmaskYAMLValue(req.Content, oldContent, key)
		}
		req.Content = unmaskYAMLListValue(req.Content, oldContent, "recovery_codes")
		req.Content = unmaskSecretMapValues(req.Content, oldContent)
		// A mask with no original to restore was saved as the secret (F72839).
		if at := leftoverMask(exposeRawSecrets(req.Content)); at != "" && leftoverMask(oldContent) == "" {
			h.deps.RecordAudit(r, "config.raw_put", "masked secret refused: "+at, false)
			jsonError(w, "cannot tell which stored secret the mask in "+at+" stands for: enter its value", http.StatusBadRequest)
			return
		}
	}

	data := []byte(req.Content)
	var probe config.Config
	if err := decodeYAMLStrict(data, &probe); err != nil {
		h.deps.RecordAudit(r, "config.raw_put", "invalid YAML", false)
		jsonError(w, "invalid YAML: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := config.ValidateWithDefaults(&probe); err != nil {
		h.deps.RecordAudit(r, "config.raw_put", "validation failed", false)
		jsonError(w, "validation failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Reload applies the key to the running server and Start refuses a public
	// admin API with no credentials or a placeholder key: refuse the file when
	// the running configuration is acceptable and the new one is not (F16400).
	if x, ok := h.deps.(interface {
		AdminExposureError(addr, apiKey string, multiUser bool) error
	}); ok {
		h.deps.RLockConfig()
		cur := h.deps.ConfigPtr().Global
		h.deps.RUnlockConfig()
		if xerr := x.AdminExposureError(probe.Global.Admin.Listen, probe.Global.Admin.APIKey, probe.Global.Users.Enabled); xerr != nil &&
			x.AdminExposureError(cur.Admin.Listen, cur.Admin.APIKey, cur.Users.Enabled) == nil {
			h.deps.RecordAudit(r, "config.raw_put", "admin exposure refused", false)
			jsonError(w, "refused: "+xerr.Error(), http.StatusBadRequest)
			return
		}
	}
	auditDetail := fmt.Sprintf("bytes: %d, domains: %d", len(data), len(probe.Domains))
	h.deps.LockPersist()
	writeErr := h.deps.AtomicWriteFile(configPath, data, 0600)
	h.deps.UnlockPersist()
	if writeErr != nil {
		h.deps.LogError("config raw put: write failed", "error", writeErr)
		h.deps.RecordAudit(r, "config.raw_put", auditDetail+" (write failed)", false)
		jsonError(w, "failed to save configuration", http.StatusInternalServerError)
		return
	}
	if err := h.deps.Reload(); err != nil {
		// The probe above reads only this file; Load also merges domains_dir
		// and includes, so a file can pass it and still fail here. Reload
		// refuses before applying anything, so the running server still has
		// the old configuration: put the old file back instead of leaving one
		// the next start or reload cannot load.
		if rerr == nil {
			h.deps.LockPersist()
			restoreErr := h.deps.AtomicWriteFile(configPath, original, 0600)
			h.deps.UnlockPersist()
			if restoreErr != nil {
				h.deps.LogError("config raw put: restore after failed reload", "error", restoreErr)
				h.deps.RecordAudit(r, "config.raw_put", auditDetail+" (reload failed, restore failed)", false)
				jsonError(w, "config saved but reload failed and the previous file could not be restored: "+err.Error(), http.StatusInternalServerError)
				return
			}
			h.deps.RecordAudit(r, "config.raw_put", auditDetail+" (reload failed, previous file restored)", false)
			jsonError(w, "reload failed, previous configuration restored: "+err.Error(), http.StatusInternalServerError)
			return
		}
		h.deps.RecordAudit(r, "config.raw_put", auditDetail+" (reload failed after persist)", false)
		jsonError(w, "config saved but reload failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "config.raw_put", auditDetail, true)
	jsonResponse(w, map[string]string{"status": "saved"})
}

// ── Settings Get/Put ──

func (h *Handler) SettingsGet(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	h.deps.RLockConfig()
	g := h.deps.ConfigPtr().Global
	h.deps.RUnlockConfig()

	result := map[string]any{
		"global.http_listen":               g.HTTPListen,
		"global.https_listen":              g.HTTPSListen,
		"global.http3":                     g.HTTP3Enabled,
		"global.worker_count":              g.WorkerCount,
		"global.max_connections":           g.MaxConnections,
		"global.pid_file":                  g.PIDFile,
		"global.web_root":                  g.WebRoot,
		"global.log_level":                 g.LogLevel,
		"global.log_format":                g.LogFormat,
		"global.access_log.enabled":        g.AccessLog.RequestLogEnabled(),
		"global.block_empty_user_agent":    g.BlockEmptyUserAgent,
		"global.timeouts.read":             g.Timeouts.Read.String(),
		"global.timeouts.read_header":      g.Timeouts.ReadHeader.String(),
		"global.timeouts.write":            g.Timeouts.Write.String(),
		"global.timeouts.idle":             g.Timeouts.Idle.String(),
		"global.timeouts.shutdown_grace":   g.Timeouts.ShutdownGrace.String(),
		"global.timeouts.max_header_bytes": g.Timeouts.MaxHeaderBytes,
		"global.admin.enabled":             g.Admin.Enabled,
		"global.admin.listen":              g.Admin.Listen,
		"global.admin.api_key":             maskSecret(g.Admin.APIKey),
		"global.users.enabled":             g.Users.Enabled,
		"global.users.allow_reseller":      g.Users.AllowReseller,
		"global.users.session_ttl":         g.Users.SessionTTL,
		"global.rate_limit.requests":       g.RateLimit.Requests,
		"global.rate_limit.window":         g.RateLimit.Window.String(),
		"global.trusted_proxies":           strings.Join(g.TrustedProxies, "\n"),
		"global.mcp.enabled":               g.MCP.Enabled,
		"global.mcp.listen":                g.MCP.Listen,
		"global.audit.record_ip":           g.Audit.RecordIP,
		"global.acme.email":                g.ACME.Email,
		"global.acme.ca_url":               g.ACME.CAURL,
		"global.acme.storage":              g.ACME.Storage,
		"global.acme.dns_provider":         g.ACME.DNSProvider,
		"global.acme.on_demand":            g.ACME.OnDemand,
		"global.acme.on_demand_ask":        g.ACME.OnDemandAsk,
		"global.cache.enabled":             g.Cache.Enabled,
		"global.cache.memory_limit":        h.deps.ByteSizeStr(g.Cache.MemoryLimit),
		"global.cache.disk_path":           g.Cache.DiskPath,
		"global.cache.default_ttl":         g.Cache.DefaultTTL,
		"global.cache.disk_limit":          h.deps.ByteSizeStr(g.Cache.DiskLimit),
		"global.cache.grace_ttl":           g.Cache.GraceTTL,
		"global.cache.purge_key":           maskSecret(g.Cache.PurgeKey),
		"global.alerting.enabled":          g.Alerting.Enabled,
		"global.alerting.webhook_url":      maskSecret(g.Alerting.WebhookURL),
		"global.alerting.slack_url":        maskSecret(g.Alerting.SlackURL),
		"global.alerting.telegram_token":   maskSecret(g.Alerting.TelegramToken),
		"global.alerting.telegram_chat_id": g.Alerting.TelegramChatID,
		"global.alerting.email_smtp_host":  g.Alerting.EmailSMTP,
		"global.alerting.email_from":       g.Alerting.EmailFrom,
		"global.alerting.email_to":         g.Alerting.EmailTo,
		"global.alerting.email_user":       g.Alerting.EmailUser,
		"global.alerting.email_password":   maskSecret(g.Alerting.EmailPassword),
		"global.backup.enabled":            g.Backup.Enabled,
		"global.backup.provider":           g.Backup.Provider,
		"global.backup.schedule":           backupScheduleShown(g.Backup),
		"global.backup.keep":               g.Backup.Keep,
		"global.backup.local.path":         g.Backup.Local.Path,
		"global.backup.s3.endpoint":        g.Backup.S3.Endpoint,
		"global.backup.s3.bucket":          g.Backup.S3.Bucket,
		"global.backup.s3.region":          g.Backup.S3.Region,
		"global.backup.s3.access_key":      maskSecret(g.Backup.S3.AccessKey),
		"global.backup.s3.secret_key":      maskSecret(g.Backup.S3.SecretKey),
		"global.backup.sftp.host":          g.Backup.SFTP.Host,
		"global.backup.sftp.port":          g.Backup.SFTP.Port,
		"global.backup.sftp.user":          g.Backup.SFTP.User,
		"global.backup.sftp.key_file":      g.Backup.SFTP.KeyFile,
		"global.backup.sftp.password":      maskSecret(g.Backup.SFTP.Password),
		"global.backup.sftp.remote_path":   g.Backup.SFTP.RemotePath,

		"global.cache.stale_while_revalidate": g.Cache.StaleWhileRevalidate,

		"global.autoblock.enabled":            g.AutoBlock.Enabled,
		"global.autoblock.dry_run":            g.AutoBlock.DryRun,
		"global.autoblock.firewall_sync":      g.AutoBlock.FirewallSync,
		"global.autoblock.feed_rate_hits":     g.AutoBlock.FeedRateHits == nil || *g.AutoBlock.FeedRateHits,
		"global.autoblock.window":             g.AutoBlock.Window.String(),
		"global.autoblock.max_connections":    intOrDefault(g.AutoBlock.MaxConnections, 600),
		"global.autoblock.max_aborts":         g.AutoBlock.MaxAborts,
		"global.autoblock.max_concurrent":     intOrDefault(g.AutoBlock.MaxConcurrent, 150),
		"global.autoblock.max_waf_hits":       g.AutoBlock.MaxWAFHits,
		"global.autoblock.max_rate_hits":      g.AutoBlock.MaxRateHits,
		"global.autoblock.max_not_found":      g.AutoBlock.MaxNotFound,
		"global.autoblock.block_duration":     g.AutoBlock.BlockDuration.String(),
		"global.autoblock.max_block_duration": g.AutoBlock.MaxBlockDuration.String(),
		"global.autoblock.escalate":           g.AutoBlock.Escalate,
		"global.autoblock.state_path":         g.AutoBlock.StatePath,
		"global.autoblock.whitelist":          strings.Join(g.AutoBlock.Whitelist, "\n"),

		"global.admin.branding.name":          g.Admin.Branding.Name,
		"global.admin.branding.logo_url":      g.Admin.Branding.LogoURL,
		"global.admin.branding.favicon_url":   g.Admin.Branding.FaviconURL,
		"global.admin.branding.primary_color": g.Admin.Branding.PrimaryColor,
		"global.admin.branding.footer_text":   g.Admin.Branding.FooterText,

		"global.admin.oauth.enabled":              g.Admin.OAuth.Enabled,
		"global.admin.oauth.google_client_id":     g.Admin.OAuth.GoogleID,
		"global.admin.oauth.google_client_secret": maskSecret(g.Admin.OAuth.GoogleSecret),
		"global.admin.oauth.github_client_id":     g.Admin.OAuth.GitHubID,
		"global.admin.oauth.github_client_secret": maskSecret(g.Admin.OAuth.GitHubSecret),
		"global.admin.oauth.allowed_emails":       strings.Join(g.Admin.OAuth.AllowedEmails, ", "),

		"global.acme.dns_credentials.api_token":         maskSecret(g.ACME.DNSCredentials["api_token"]),
		"global.acme.dns_credentials.api_key":           maskSecret(g.ACME.DNSCredentials["api_key"]),
		"global.acme.dns_credentials.access_key_id":     maskSecret(route53Credential(g.ACME.DNSCredentials, "access_key", "access_key_id")),
		"global.acme.dns_credentials.secret_access_key": maskSecret(route53Credential(g.ACME.DNSCredentials, "secret_key", "secret_access_key")),

		"global.watchdog.enabled":      g.Watchdog.Enabled,
		"global.watchdog.interval":     g.Watchdog.Interval.String(),
		"global.watchdog.timeout":      g.Watchdog.Timeout.String(),
		"global.watchdog.failures":     g.Watchdog.Failures,
		"global.watchdog.self_restart": g.Watchdog.SelfRestart,
	}
	jsonResponse(w, result)
}

func (h *Handler) SettingsPut(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var updates map[string]any
	if err := json.NewDecoder(r.Body).Decode(&updates); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	h.deps.LockConfig()
	cfg := h.deps.ConfigPtr()
	prev := cfg.Global
	g := &cfg.Global
	var unknown, unreadable []string
	for key, val := range updates {
		// Durations, sizes, integers and booleans are read the way the loader
		// reads them, or refused: the helpers below used to turn whatever they
		// did not understand into 0 or false and report the change as saved
		// (F14000-F14003).
		if kind := settingKinds[key]; kind != 0 {
			nv, ok := normalizeSettingValue(kind, val)
			if !ok {
				unreadable = append(unreadable, key)
				continue
			}
			val = nv
		}
		// Text: null, a list or an object was saved as Go prints it, "<nil>" (F73534).
		switch val.(type) {
		case nil, []any, map[string]any:
			unreadable = append(unreadable, key)
			continue
		}
		sv := settingString(val)
		// SettingsGet returns masked secrets (****last4). Never persist those
		// back — a Save that includes an untouched secret field would otherwise
		// replace the real credential and lock the operator out (issue #43).
		if isSettingsSecretKey(key) && isMaskedSecretValue(sv) {
			continue
		}
		switch key {
		case "global.http_listen":
			g.HTTPListen = sv
		case "global.https_listen":
			g.HTTPSListen = sv
		case "global.http3":
			g.HTTP3Enabled = sv == "true"
		case "global.worker_count":
			g.WorkerCount = sv
		case "global.max_connections":
			g.MaxConnections = h.deps.ToInt(val)
		case "global.pid_file":
			g.PIDFile = sv
		case "global.web_root":
			g.WebRoot = sv
		case "global.log_level":
			g.LogLevel = sv
		case "global.log_format":
			g.LogFormat = sv
		case "global.block_empty_user_agent":
			g.BlockEmptyUserAgent = sv == "true"
		case "global.access_log.enabled":
			// Stored as *bool so an absent block still means on; the panel
			// always sends an explicit value, so take the pointer either way.
			g.AccessLog.Enabled = config.BoolPtr(sv == "true")
		case "global.timeouts.read":
			g.Timeouts.Read = h.deps.ParseDur(sv)
		case "global.timeouts.read_header":
			g.Timeouts.ReadHeader = h.deps.ParseDur(sv)
		case "global.timeouts.write":
			g.Timeouts.Write = h.deps.ParseDur(sv)
		case "global.timeouts.idle":
			g.Timeouts.Idle = h.deps.ParseDur(sv)
		case "global.timeouts.shutdown_grace":
			g.Timeouts.ShutdownGrace = h.deps.ParseDur(sv)
		case "global.timeouts.max_header_bytes":
			g.Timeouts.MaxHeaderBytes = h.deps.ToInt(val)
		case "global.admin.enabled":
			g.Admin.Enabled = sv == "true"
		case "global.admin.listen":
			g.Admin.Listen = sv
		case "global.admin.api_key":
			g.Admin.APIKey = sv
		case "global.users.enabled":
			g.Users.Enabled = sv == "true"
		case "global.users.allow_reseller":
			g.Users.AllowReseller = sv == "true"
		case "global.users.session_ttl":
			g.Users.SessionTTL = h.deps.ToInt(val)
		case "global.rate_limit.requests":
			g.RateLimit.Requests = h.deps.ToInt(val)
		case "global.rate_limit.window":
			g.RateLimit.Window = h.deps.ParseDur(sv)
		case "global.trusted_proxies":
			g.TrustedProxies = splitListField(sv)
		case "global.mcp.enabled":
			g.MCP.Enabled = sv == "true"
		case "global.audit.record_ip":
			g.Audit.RecordIP = sv == "true"
		case "global.mcp.listen":
			g.MCP.Listen = sv
		case "global.acme.email":
			g.ACME.Email = sv
		case "global.acme.ca_url":
			g.ACME.CAURL = sv
		case "global.acme.storage":
			g.ACME.Storage = sv
		case "global.acme.dns_provider":
			// The server compares the exact name; any other did nothing (F73536).
			name := strings.ToLower(strings.TrimSpace(sv))
			if name != "" && !config.KnownACMEDNSProvider(name) {
				unreadable = append(unreadable, key+" (one of "+strings.Join(config.ACMEDNSProviderNames(), ", ")+")")
				continue
			}
			g.ACME.DNSProvider = name
		case "global.acme.on_demand":
			g.ACME.OnDemand = sv == "true"
		case "global.acme.on_demand_ask":
			g.ACME.OnDemandAsk = sv
		case "global.cache.enabled":
			g.Cache.Enabled = sv == "true"
		case "global.cache.memory_limit":
			g.Cache.MemoryLimit = h.deps.ParseBS(sv)
		case "global.cache.disk_path":
			g.Cache.DiskPath = sv
		case "global.cache.disk_limit":
			g.Cache.DiskLimit = h.deps.ParseBS(sv)
		case "global.cache.default_ttl":
			g.Cache.DefaultTTL = h.deps.ToInt(val)
		case "global.cache.grace_ttl":
			g.Cache.GraceTTL = h.deps.ToInt(val)
		case "global.cache.stale_while_revalidate":
			g.Cache.StaleWhileRevalidate = sv == "true"
		case "global.cache.purge_key":
			g.Cache.PurgeKey = sv
		case "global.alerting.enabled":
			g.Alerting.Enabled = sv == "true"
		case "global.alerting.webhook_url":
			g.Alerting.WebhookURL = sv
		case "global.alerting.slack_url":
			g.Alerting.SlackURL = sv
		case "global.alerting.telegram_token":
			g.Alerting.TelegramToken = sv
		case "global.alerting.telegram_chat_id":
			g.Alerting.TelegramChatID = sv
		case "global.backup.enabled":
			g.Backup.Enabled = sv == "true"
		case "global.backup.provider":
			g.Backup.Provider = sv
		case "global.backup.schedule":
			// A cron expression and an interval are alternatives; setting one
			// clears the other so the one just saved is the one that runs.
			if len(strings.Fields(sv)) == 5 {
				g.Backup.Cron, g.Backup.Schedule = sv, ""
			} else {
				g.Backup.Schedule, g.Backup.Cron = sv, ""
			}
		case "global.backup.keep":
			g.Backup.Keep = h.deps.ToInt(val)
		case "global.backup.local.path":
			g.Backup.Local.Path = sv
		case "global.backup.s3.endpoint":
			g.Backup.S3.Endpoint = sv
		case "global.backup.s3.bucket":
			g.Backup.S3.Bucket = sv
		case "global.backup.s3.region":
			g.Backup.S3.Region = sv
		case "global.backup.s3.access_key":
			g.Backup.S3.AccessKey = sv
		case "global.backup.s3.secret_key":
			g.Backup.S3.SecretKey = sv
		case "global.backup.sftp.host":
			g.Backup.SFTP.Host = sv
		case "global.backup.sftp.port":
			g.Backup.SFTP.Port = h.deps.ToInt(val)
		case "global.backup.sftp.user":
			g.Backup.SFTP.User = sv
		case "global.backup.sftp.key_file":
			g.Backup.SFTP.KeyFile = sv
		case "global.backup.sftp.password":
			g.Backup.SFTP.Password = sv
		case "global.backup.sftp.remote_path":
			g.Backup.SFTP.RemotePath = sv
		case "global.alerting.email_smtp_host":
			g.Alerting.EmailSMTP = sv
		case "global.alerting.email_from":
			g.Alerting.EmailFrom = sv
		case "global.alerting.email_to":
			g.Alerting.EmailTo = sv
		case "global.alerting.email_user":
			g.Alerting.EmailUser = sv
		case "global.alerting.email_password":
			g.Alerting.EmailPassword = sv

		case "global.autoblock.enabled":
			g.AutoBlock.Enabled = sv == "true"
		case "global.autoblock.dry_run":
			g.AutoBlock.DryRun = sv == "true"
		case "global.autoblock.firewall_sync":
			g.AutoBlock.FirewallSync = sv == "true"
		case "global.autoblock.feed_rate_hits":
			g.AutoBlock.FeedRateHits = config.BoolPtr(sv == "true")
		case "global.autoblock.window":
			g.AutoBlock.Window = h.deps.ParseDur(sv)
		case "global.autoblock.max_connections":
			g.AutoBlock.MaxConnections = intPtrVal(h.deps.ToInt(val))
		case "global.autoblock.max_aborts":
			g.AutoBlock.MaxAborts = h.deps.ToInt(val)
		case "global.autoblock.max_concurrent":
			g.AutoBlock.MaxConcurrent = intPtrVal(h.deps.ToInt(val))
		case "global.autoblock.max_waf_hits":
			g.AutoBlock.MaxWAFHits = h.deps.ToInt(val)
		case "global.autoblock.max_rate_hits":
			g.AutoBlock.MaxRateHits = h.deps.ToInt(val)
		case "global.autoblock.max_not_found":
			g.AutoBlock.MaxNotFound = h.deps.ToInt(val)
		case "global.autoblock.block_duration":
			g.AutoBlock.BlockDuration = h.deps.ParseDur(sv)
		case "global.autoblock.max_block_duration":
			g.AutoBlock.MaxBlockDuration = h.deps.ParseDur(sv)
		case "global.autoblock.escalate":
			g.AutoBlock.Escalate = sv == "true"
		case "global.autoblock.state_path":
			g.AutoBlock.StatePath = sv
		case "global.autoblock.whitelist":
			g.AutoBlock.Whitelist = splitListField(sv)

		case "global.watchdog.enabled":
			g.Watchdog.Enabled = sv == "true"
		case "global.watchdog.interval":
			g.Watchdog.Interval = h.deps.ParseDur(sv)
		case "global.watchdog.timeout":
			g.Watchdog.Timeout = h.deps.ParseDur(sv)
		case "global.watchdog.failures":
			g.Watchdog.Failures = h.deps.ToInt(val)
		case "global.watchdog.self_restart":
			g.Watchdog.SelfRestart = sv == "true"

		// The settings page sends these too (F13700). They used to fall
		// through the switch and be reported as saved.
		case "global.admin.branding.name":
			g.Admin.Branding.Name = sv
		case "global.admin.branding.logo_url":
			g.Admin.Branding.LogoURL = sv
		case "global.admin.branding.favicon_url":
			g.Admin.Branding.FaviconURL = sv
		case "global.admin.branding.primary_color":
			g.Admin.Branding.PrimaryColor = sv
		case "global.admin.branding.footer_text":
			g.Admin.Branding.FooterText = sv
		case "global.admin.oauth.enabled":
			g.Admin.OAuth.Enabled = sv == "true"
		case "global.admin.oauth.google_client_id":
			g.Admin.OAuth.GoogleID = sv
		case "global.admin.oauth.google_client_secret":
			g.Admin.OAuth.GoogleSecret = sv
		case "global.admin.oauth.github_client_id":
			g.Admin.OAuth.GitHubID = sv
		case "global.admin.oauth.github_client_secret":
			g.Admin.OAuth.GitHubSecret = sv
		case "global.admin.oauth.allowed_emails":
			g.Admin.OAuth.AllowedEmails = splitListField(sv)
		case "global.acme.dns_credentials.api_token":
			g.ACME.DNSCredentials = withDNSCredential(g.ACME.DNSCredentials, "api_token", sv)
		case "global.acme.dns_credentials.api_key":
			g.ACME.DNSCredentials = withDNSCredential(g.ACME.DNSCredentials, "api_key", sv)
		case "global.acme.dns_credentials.access_key_id":
			// The DNS and ACME code reads access_key/secret_key. The loader fills
			// those from the panel's names only while they are empty, so a
			// replaced key has to be stored under both (F73224).
			g.ACME.DNSCredentials = withDNSCredential(g.ACME.DNSCredentials, "access_key_id", sv)
			g.ACME.DNSCredentials = withDNSCredential(g.ACME.DNSCredentials, "access_key", sv)
		case "global.acme.dns_credentials.secret_access_key":
			g.ACME.DNSCredentials = withDNSCredential(g.ACME.DNSCredentials, "secret_access_key", sv)
			g.ACME.DNSCredentials = withDNSCredential(g.ACME.DNSCredentials, "secret_key", sv)

		default:
			unknown = append(unknown, key)
		}
	}
	// A key the switch does not know used to be counted as saved while
	// changing nothing, so a misspelled "global.rate_limt.requests" left the
	// operator believing a limit was set. Refuse the whole request instead of
	// applying the keys that happened to be spelled right.
	if len(unknown) > 0 || len(unreadable) > 0 {
		cfg.Global = prev
		h.deps.UnlockConfig()
		sort.Strings(unknown)
		sort.Strings(unreadable)
		var parts []string
		if len(unknown) > 0 {
			parts = append(parts, "unknown settings keys: "+strings.Join(unknown, ", "))
		}
		if len(unreadable) > 0 {
			parts = append(parts, "unreadable values for: "+strings.Join(unreadable, ", "))
		}
		msg := strings.Join(parts, "; ")
		h.deps.RecordAudit(r, "settings.update", msg, false)
		jsonError(w, msg, http.StatusBadRequest)
		return
	}
	// Refuse a change config.Load would reject: once persisted it would stop
	// the next start or reload. The switch above only assigns fields, so
	// restoring the struct copy undoes it. An already-invalid config is left
	// to save as before.
	if verr := settingsConfigError(cfg); verr != nil {
		next := cfg.Global
		cfg.Global = prev
		if settingsConfigError(cfg) == nil {
			h.deps.UnlockConfig()
			h.deps.RecordAudit(r, "settings.update", "validation failed", false)
			jsonError(w, "invalid settings: "+verr.Error(), http.StatusBadRequest)
			return
		}
		cfg.Global = next
	}
	// Start refuses to bind the admin API on a public address without
	// credentials or behind a well-known placeholder key. The key is rotated
	// on the running server at once, so a change that reaches that state
	// would leave a public API open or guessable now and stop the admin API
	// from coming up after the next restart. Refuse it when the state before
	// the change was acceptable (F16400).
	if x, ok := h.deps.(interface {
		AdminExposureError(addr, apiKey string, multiUser bool) error
	}); ok {
		if xerr := x.AdminExposureError(g.Admin.Listen, g.Admin.APIKey, g.Users.Enabled); xerr != nil &&
			x.AdminExposureError(prev.Admin.Listen, prev.Admin.APIKey, prev.Users.Enabled) == nil {
			cfg.Global = prev
			h.deps.UnlockConfig()
			h.deps.RecordAudit(r, "settings.update", "admin exposure refused", false)
			jsonError(w, "refused: "+xerr.Error(), http.StatusBadRequest)
			return
		}
	}
	applied := cfg.Global
	h.deps.UnlockConfig()
	if err := h.deps.PersistConfig(); err != nil {
		// A rejected save must not stay live until restart: an api_key change
		// would already be the one authenticating requests (F64200). When
		// another request changed the settings meanwhile, its own save wrote
		// this change too, so it is not undone.
		h.deps.LockConfig()
		if reflect.DeepEqual(cfg.Global, applied) {
			cfg.Global = prev
		}
		h.deps.UnlockConfig()
		h.deps.RecordAudit(r, "settings.update", err.Error(), false)
		jsonError(w, "failed to persist settings", http.StatusInternalServerError)
		return
	}
	h.deps.EnsureAuthManagerFromConfig()
	h.deps.RecordAudit(r, "settings.update", fmt.Sprintf("%d fields", len(updates)), true)
	jsonResponse(w, map[string]any{"status": "saved", "updated": len(updates)})
}

type settingKind int

const (
	kindDuration settingKind = iota + 1
	kindByteSize
	kindInt
	kindBool
	kindBackupSchedule
)

// settingKinds lists the scalar settings whose value the PUT switch hands to a
// parser that cannot report a bad value.
var settingKinds = map[string]settingKind{
	"global.timeouts.read":                kindDuration,
	"global.timeouts.read_header":         kindDuration,
	"global.timeouts.write":               kindDuration,
	"global.timeouts.idle":                kindDuration,
	"global.timeouts.shutdown_grace":      kindDuration,
	"global.rate_limit.window":            kindDuration,
	"global.autoblock.window":             kindDuration,
	"global.autoblock.block_duration":     kindDuration,
	"global.autoblock.max_block_duration": kindDuration,
	"global.watchdog.interval":            kindDuration,
	"global.watchdog.timeout":             kindDuration,

	"global.backup.schedule": kindBackupSchedule,

	"global.cache.memory_limit": kindByteSize,
	"global.cache.disk_limit":   kindByteSize,

	"global.max_connections":           kindInt,
	"global.timeouts.max_header_bytes": kindInt,
	"global.users.session_ttl":         kindInt,
	"global.rate_limit.requests":       kindInt,
	"global.cache.default_ttl":         kindInt,
	"global.cache.grace_ttl":           kindInt,
	"global.backup.keep":               kindInt,
	"global.backup.sftp.port":          kindInt,
	"global.autoblock.max_connections": kindInt,
	"global.autoblock.max_aborts":      kindInt,
	"global.autoblock.max_concurrent":  kindInt,
	"global.autoblock.max_waf_hits":    kindInt,
	"global.autoblock.max_rate_hits":   kindInt,
	"global.autoblock.max_not_found":   kindInt,
	"global.watchdog.failures":         kindInt,

	"global.http3":                        kindBool,
	"global.access_log.enabled":           kindBool,
	"global.block_empty_user_agent":       kindBool,
	"global.admin.enabled":                kindBool,
	"global.admin.oauth.enabled":          kindBool,
	"global.users.enabled":                kindBool,
	"global.users.allow_reseller":         kindBool,
	"global.mcp.enabled":                  kindBool,
	"global.audit.record_ip":              kindBool,
	"global.acme.on_demand":               kindBool,
	"global.cache.enabled":                kindBool,
	"global.cache.stale_while_revalidate": kindBool,
	"global.alerting.enabled":             kindBool,
	"global.backup.enabled":               kindBool,
	"global.autoblock.enabled":            kindBool,
	"global.autoblock.dry_run":            kindBool,
	"global.autoblock.firewall_sync":      kindBool,
	"global.autoblock.feed_rate_hits":     kindBool,
	"global.autoblock.escalate":           kindBool,
	"global.watchdog.enabled":             kindBool,
	"global.watchdog.self_restart":        kindBool,
}

// settingString renders a JSON value as text. A float64 is printed without an
// exponent: %v writes 268435456 as 2.68435456e+08, which no size parser reads.
func settingString(val any) string {
	if f, ok := val.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return fmt.Sprintf("%v", val)
}

// normalizeSettingValue returns val in the form the switch's parser reads
// correctly, or false when val is not a value the setting can hold.
func normalizeSettingValue(kind settingKind, val any) (any, bool) {
	switch kind {
	case kindDuration:
		d, ok := settingDuration(val)
		if !ok {
			return nil, false
		}
		return d.String(), true
	case kindByteSize:
		n, ok := settingByteSize(val)
		if !ok {
			return nil, false
		}
		return strconv.FormatInt(n, 10), true
	case kindInt:
		n, ok := settingInt(val)
		if !ok {
			return nil, false
		}
		return n, true
	case kindBool:
		b, ok := settingBool(val)
		if !ok {
			return nil, false
		}
		return b, true
	case kindBackupSchedule:
		v, ok := settingBackupSchedule(val)
		if !ok {
			return nil, false
		}
		return v, true
	}
	return val, true
}

// settingBackupSchedule accepts what the scheduler can run: a five-field cron
// expression, a positive Go duration, or the "<N>d" day shorthand the backup
// page shows (stored as hours, as the schedule endpoint stores it). Empty
// switches the schedule off.
func settingBackupSchedule(val any) (string, bool) {
	v, ok := val.(string)
	if !ok {
		return "", false
	}
	s := strings.TrimSpace(v)
	if s == "" {
		return "", true
	}
	if len(strings.Fields(s)) == 5 {
		return s, backup.ValidCronExpression(s)
	}
	if d, err := time.ParseDuration(s); err == nil {
		return s, d > 0
	}
	if n, found := strings.CutSuffix(s, "d"); found && n != "" {
		if days, err := strconv.Atoi(n); err == nil && days > 0 && days <= 3650 {
			return (time.Duration(days) * 24 * time.Hour).String(), true
		}
	}
	return "", false
}

// backupScheduleShown is the schedule that actually runs: the cron expression
// when one is set (startup prefers it), else the interval.
func backupScheduleShown(b config.BackupConfig) string {
	if b.Cron != "" {
		return b.Cron
	}
	return b.Schedule
}

// settingDuration reads a duration the way config.Duration does: a Go duration
// string, or a bare number of seconds. An empty string clears the setting.
func settingDuration(val any) (time.Duration, bool) {
	switch v := val.(type) {
	case float64:
		return secondsToDuration(v)
	case int:
		return secondsToDuration(float64(v))
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, true
		}
		if d, err := time.ParseDuration(s); err == nil {
			return d, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return secondsToDuration(f)
		}
	}
	return 0, false
}

func secondsToDuration(secs float64) (time.Duration, bool) {
	n := secs * float64(time.Second)
	if math.IsNaN(n) || n >= 1<<63 || n < -1<<63 {
		return 0, false
	}
	return time.Duration(n), true
}

// settingByteSize reads a size the way config.ByteSize does: a size string
// ("256MB", "1.5GB") or a bare number of bytes. An empty string clears it.
func settingByteSize(val any) (int64, bool) {
	switch v := val.(type) {
	case float64:
		if v != math.Trunc(v) || v < 0 || v >= 1<<63 {
			return 0, false
		}
		return int64(v), true
	case int:
		return int64(v), v >= 0
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, true
		}
		var b config.ByteSize
		if err := json.Unmarshal([]byte(strconv.Quote(s)), &b); err != nil || b < 0 {
			return 0, false
		}
		return int64(b), true
	}
	return 0, false
}

// settingInt accepts a whole number, or text holding one; empty clears.
func settingInt(val any) (int, bool) {
	switch v := val.(type) {
	case float64:
		if v != math.Trunc(v) || v < math.MinInt32 || v > math.MaxInt32 {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, true
		}
		n, err := strconv.Atoi(s)
		return n, err == nil
	}
	return 0, false
}

// settingBool accepts a JSON boolean or the text "true" or "false" in any case.
// Anything else used to read as false, which switches a protection off.
func settingBool(val any) (bool, bool) {
	switch v := val.(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			return true, true
		case "false", "":
			return false, true
		}
	}
	return false, false
}

// decodeYAMLStrict parses operator-written YAML and refuses a key the target
// has no field for. yaml.Unmarshal drops such a key, and so does config.Load
// on every start, so a mistyped "blocked_path" or "log_levl" was saved and
// reloaded as if it were applied while the setting never existed (F13702). An
// empty document is accepted, as yaml.Unmarshal accepts it.
func decodeYAMLStrict(data []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// settingsConfigError reports whether cfg would fail config.Load's validation.
// It checks a YAML round-trip copy so applying defaults never touches cfg.
func settingsConfigError(cfg *config.Config) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	var probe config.Config
	if err := yaml.Unmarshal(data, &probe); err != nil {
		return err
	}
	return config.ValidateWithDefaults(&probe)
}

// ── YAML masking helpers ──

const secretMask = `"********"`

// unmaskYAMLValue is the inverse of maskYAMLValue for the raw config editor.
// The editor shows secrets as "********"; on save, any secret line still
// holding that mask must be restored from the on-disk value instead of being
// written literally (which would overwrite the real secret with "********").
// A line the operator actually changed keeps its new value. See
// restoreMaskedLines for how a line finds its original.
func unmaskYAMLValue(newContent, oldContent, key string) string {
	return restoreMaskedLines(newContent, oldContent, func(_, k string) bool { return k == key })
}

// isRawMask reports whether a raw config value is the editor's mask.
func isRawMask(val string) bool { return val == secretMask || val == "********" }

// restoreMaskedLines replaces the mask in every line whose parent path and key
// match selects by the value of the same key in oldContent: in the same section
// and, inside a list, in the same item, known by its host, url, name or (a location) match.
// Position alone gave a webhook or domain its neighbour's secret once one before
// it was added, moved or removed (F72839). It only decides for items without
// such a name and for a renamed one, when neither name exists on the other side.
// Several items of one name are told apart by order while their number is
// unchanged. A mask without an original is left in place.
func restoreMaskedLines(newContent, oldContent string, match func(path, key string) bool) string {
	type original struct {
		val  string
		item *yamlItem
	}
	byName, byPlace := map[string][]string{}, map[string]original{}
	oldLines := strings.Split(oldContent, "\n")
	oldPos, oldItems := yamlPositions(oldLines)
	for i, line := range oldLines {
		_, key, val, ok := yamlKeyValue(line)
		if !ok || !match(oldPos[i].path, key) {
			continue
		}
		at := oldPos[i].item
		byName[at.label()+oldPos[i].path+"."+key] = append(byName[at.label()+oldPos[i].path+"."+key], val)
		byPlace[at.placeLabel()+oldPos[i].path+"."+key] = original{val, at}
	}
	newLines := strings.Split(newContent, "\n")
	newPos, newItems := yamlPositions(newLines)
	occ := map[string]int{}
	for i, line := range newLines {
		head, key, val, ok := yamlKeyValue(line)
		if !ok || !match(newPos[i].path, key) {
			continue
		}
		at := newPos[i].item
		id := at.label() + newPos[i].path + "." + key
		n := occ[id]
		occ[id]++
		if !isRawMask(val) {
			continue
		}
		if n < len(byName[id]) {
			newLines[i] = head + ": " + byName[id][n]
		} else if o, ok := byPlace[at.placeLabel()+newPos[i].path+"."+key]; ok && at != nil &&
			!oldItems[at.group] && !newItems[o.item.group] {
			newLines[i] = head + ": " + o.val
		}
	}
	return strings.Join(newLines, "\n")
}

// leftoverMask returns the path of the first secret in content whose value is
// the editor's mask, "" when there is none.
func leftoverMask(content string) string {
	lines := strings.Split(content, "\n")
	pos, _ := yamlPositions(lines)
	for i, line := range lines {
		_, key, val, ok := yamlKeyValue(line)
		if ok && isRawMask(val) && (isSecretMapPath(pos[i].path) || slices.Contains(rawSecretKeys, key)) {
			return strings.TrimPrefix(pos[i].path+"."+key, ".")
		}
	}
	return ""
}

// yamlKeyValue splits a "key: value" line, also one that starts a list item.
// head is the line up to the colon, key is without quotes, val is trimmed.
func yamlKeyValue(line string) (head, key, val string, ok bool) {
	rest := strings.TrimLeft(line, " \t")
	for strings.HasPrefix(rest, "- ") {
		rest = strings.TrimLeft(rest[2:], " ")
	}
	if rest == "" || rest[0] == '#' {
		return "", "", "", false
	}
	from := 0
	if rest[0] == '"' || rest[0] == '\'' {
		end := strings.IndexByte(rest[1:], rest[0])
		if end < 0 {
			return "", "", "", false
		}
		from = end + 2
	}
	colon := strings.IndexByte(rest[from:], ':')
	if colon < 0 {
		return "", "", "", false
	}
	colon += from
	return line[:len(line)-len(rest)+colon], strings.Trim(strings.TrimSpace(rest[:colon]), `"'`), strings.TrimSpace(rest[colon+1:]), true
}

// yamlItem is one list item of a YAML text.
type yamlItem struct {
	parent *yamlItem // the item its list is in
	path   string    // of the list
	name   string    // its host, url, name or match
	index  int       // place in the list
	group  string    // shared by the items of one name in one list
	nth, n int       // which one of the group, and how many there are
}

func (it *yamlItem) label() string {
	switch {
	case it == nil:
		return ""
	case it.name == "":
		return fmt.Sprintf("%s#%d|", it.group, it.index)
	}
	return fmt.Sprintf("%s%d/%d|", it.group, it.nth, it.n)
}

func (it *yamlItem) placeLabel() string {
	if it == nil {
		return ""
	}
	return fmt.Sprintf("%s%s#%d|", it.parent.placeLabel(), it.path, it.index)
}

// yamlPosition is where a line stands: the dot-joined keys of the mappings
// enclosing it ("-" marks a list item) and the innermost list item.
type yamlPosition struct {
	path string
	item *yamlItem
}

// yamlPositions derives the position of each line from its indentation, and the
// set of item groups in the text. Blank and comment lines get no position.
func yamlPositions(lines []string) ([]yamlPosition, map[string]bool) {
	type level struct {
		indent int
		key    string
		item   *yamlItem // set for a list item
		items  int       // how many items the list under this key has so far
	}
	var stack []level
	var all []*yamlItem
	pos := make([]yamlPosition, len(lines))
	here := func() yamlPosition {
		keys := make([]string, len(stack))
		var item *yamlItem
		for j, l := range stack {
			keys[j] = l.key
			if l.item != nil {
				item = l.item
			}
		}
		return yamlPosition{strings.Join(keys, "."), item}
	}
	for i, line := range lines {
		content := strings.TrimLeft(line, " \t")
		if content == "" || strings.HasPrefix(content, "#") {
			continue
		}
		indent := len(line) - len(content)
		for strings.HasPrefix(content, "- ") || content == "-" {
			// A list may be written at the indentation of its own key, which it
			// then does not close (F72841).
			for len(stack) > 0 && (stack[len(stack)-1].indent > indent ||
				stack[len(stack)-1].indent == indent && stack[len(stack)-1].item != nil) {
				stack = stack[:len(stack)-1]
			}
			at := here()
			item := &yamlItem{parent: at.item, path: at.path}
			if len(stack) > 0 {
				item.index = stack[len(stack)-1].items
				stack[len(stack)-1].items++
			} else {
				item.index = len(all)
			}
			all = append(all, item)
			stack = append(stack, level{indent: indent, key: "-", item: item})
			rest := strings.TrimLeft(content[1:], " ")
			indent += len(content) - len(rest)
			content = rest
		}
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		pos[i] = here()
		if _, key, val, ok := yamlKeyValue(content); ok {
			if len(stack) > 0 && stack[len(stack)-1].item != nil && (key == "host" || key == "url" || key == "name" || key == "match") {
				if it := stack[len(stack)-1].item; it.name == "" {
					val, _, _ = strings.Cut(val, " #")
					it.name = strings.Trim(strings.TrimSpace(val), `"'`)
				}
			}
			stack = append(stack, level{indent: indent, key: key})
		}
	}
	// Parents come before their children, so a parent's label is final here once
	// its whole group has been counted.
	groups := map[string]bool{}
	for depth := 0; ; depth++ {
		var same []*yamlItem
		for _, it := range all {
			d := 0
			for p := it.parent; p != nil; p = p.parent {
				d++
			}
			if d == depth {
				same = append(same, it)
			}
		}
		if len(same) == 0 {
			return pos, groups
		}
		count := map[string]int{}
		for _, it := range same {
			it.group = it.parent.label() + it.path + "=" + it.name + "|"
			it.nth = count[it.group]
			count[it.group]++
			groups[it.group] = true
		}
		for _, it := range same {
			it.n = count[it.group]
		}
	}
}

// unmaskYAMLListValue restores masked list items (e.g. recovery_codes) from the
// on-disk list, by position, when the submitted item still holds the mask.
func unmaskYAMLListValue(newContent, oldContent, key string) string {
	// Collect original list items for key, in order.
	collect := func(content string) []string {
		var items []string
		inList := false
		keyIndent := 0
		for _, line := range strings.Split(content, "\n") {
			trimmed := strings.TrimSpace(line)
			if !inList {
				if strings.HasPrefix(trimmed, key+":") {
					idx := strings.Index(line, key+":")
					if strings.TrimSpace(line[idx+len(key)+1:]) == "" {
						inList = true
						keyIndent = idx
					}
				}
				continue
			}
			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			if trimmed != "" && indent >= keyIndent && strings.HasPrefix(trimmed, "-") {
				items = append(items, strings.TrimSpace(strings.TrimPrefix(trimmed, "-")))
				continue
			}
			inList = false
		}
		return items
	}
	origs := collect(oldContent)

	occ := 0
	inList := false
	keyIndent := 0
	var out strings.Builder
	for _, line := range strings.Split(newContent, "\n") {
		trimmed := strings.TrimSpace(line)
		if !inList {
			if strings.HasPrefix(trimmed, key+":") && strings.TrimSpace(line[strings.Index(line, key+":")+len(key)+1:]) == "" {
				inList = true
				keyIndent = strings.Index(line, key+":")
			}
			out.WriteString(line)
			out.WriteByte('\n')
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if trimmed != "" && indent >= keyIndent && strings.HasPrefix(trimmed, "-") {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
			if (val == secretMask || val == "********") && occ < len(origs) {
				out.WriteString(line[:indent] + "- " + origs[occ])
			} else {
				out.WriteString(line)
			}
			occ++
			out.WriteByte('\n')
			continue
		}
		inList = false
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// MaskWebhookHeaders returns a copy of a webhook's custom headers with every
// value masked: the values are credentials (Authorization, API keys) and the
// returned map must not alias the live one (F10100).
func MaskWebhookHeaders(h map[string]string) map[string]string {
	if h == nil {
		return nil
	}
	out := make(map[string]string, len(h))
	for k, v := range h {
		if v == "" {
			out[k] = ""
			continue
		}
		out[k] = "********"
	}
	return out
}

// restoreMaskedHeaders puts the live header values back where the submitted
// webhook still carries the mask. They come from live[src], the webhook the
// masked secret came from, when src >= 0; otherwise the n-th submitted entry
// for a URL maps to the n-th live entry for it. A masked value with no live
// counterpart cannot be restored and is rejected.
func restoreMaskedHeaders(wh *config.WebhookConfig, live []config.WebhookConfig, n, src int) error {
	masked := false
	for _, v := range wh.Headers {
		if isMaskedSecretValue(v) {
			masked = true
			break
		}
	}
	if !masked {
		return nil
	}
	var old *config.WebhookConfig
	if src >= 0 && src < len(live) {
		old = &live[src]
	}
	for i := range live {
		if old != nil {
			break
		}
		if live[i].URL != wh.URL {
			continue
		}
		if n == 0 {
			old = &live[i]
			break
		}
		n--
	}
	hdrs := make(map[string]string, len(wh.Headers))
	for k, v := range wh.Headers {
		if isMaskedSecretValue(v) {
			ov, ok := "", false
			if old != nil {
				ov, ok = old.Headers[k]
			}
			if !ok {
				return fmt.Errorf("masked header %q for unknown webhook: %s", k, wh.URL)
			}
			v = ov
		}
		hdrs[k] = v
	}
	wh.Headers = hdrs
	return nil
}

// isSecretMapPath reports whether path (as yamlPositions gives it) is a map
// whose values are all secrets under arbitrary keys, which cannot go through the
// fixed rawSecretKeys list: a webhook's custom headers (F10100) and the password
// hashes of basic-auth users (F73011).
func isSecretMapPath(path string) bool {
	switch path {
	case "global.webhooks.-.headers", "domains.-.basic_auth.users", "domains.-.locations.-.basic_auth.users":
		return true
	}
	return false
}

// exposeRawSecrets returns content with every secret on a "key: value" line of
// its own, which is what the masking below works on. A secret in flow style, or
// one whose value goes on over further lines, was shown in clear text (F73011).
// Such a file is written again in block style, comments included; any other
// content is returned as it is.
func exposeRawSecrets(content string) string {
	dec := yaml.NewDecoder(strings.NewReader(content))
	var doc, more yaml.Node
	if dec.Decode(&doc) != nil || dec.Decode(&more) != io.EOF {
		return content
	}
	lines := strings.Split(content, "\n")
	hidden := false
	// walk reports whether n holds a secret, and takes the flow style off every
	// collection that does.
	var walk func(n *yaml.Node, path string) bool
	walk = func(n *yaml.Node, path string) bool {
		found := false
		switch n.Kind {
		case yaml.DocumentNode:
			return walk(n.Content[0], path)
		case yaml.SequenceNode:
			for _, c := range n.Content {
				found = walk(c, strings.TrimPrefix(path+".-", ".")) || found
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				switch {
				case v.Kind == yaml.ScalarNode && (isSecretMapPath(path) || slices.Contains(rawSecretKeys, k.Value)):
					found = true
					if !onOwnLine(lines, k, v) {
						hidden = true
						if v.Tag == "!!str" {
							v.Style = yaml.DoubleQuotedStyle // keeps a line break on the line
						}
					}
				case v.Kind == yaml.SequenceNode && k.Value == "recovery_codes" && len(v.Content) > 0:
					found = true
					hidden = hidden || v.Style&yaml.FlowStyle != 0 || n.Style&yaml.FlowStyle != 0
					v.Style &^= yaml.FlowStyle
				default:
					found = walk(v, strings.TrimPrefix(path+"."+k.Value, ".")) || found
				}
			}
		}
		if found {
			n.Style &^= yaml.FlowStyle
		}
		return found
	}
	walk(&doc, "")
	if !hidden {
		return content
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if enc.Encode(&doc) != nil || enc.Close() != nil {
		return content
	}
	return out.String()
}

// onOwnLine reports whether the line of k holds just k and all of v.
func onOwnLine(lines []string, k, v *yaml.Node) bool {
	if v.Value == "" {
		return true // nothing to hide
	}
	if k.Line < 1 || k.Line > len(lines) {
		return false
	}
	_, key, val, ok := yamlKeyValue(lines[k.Line-1])
	var alone yaml.Node
	return ok && key == k.Value && yaml.Unmarshal([]byte(val), &alone) == nil && len(alone.Content) == 1 &&
		alone.Content[0].Kind == yaml.ScalarNode && alone.Content[0].Value == v.Value
}

// maskSecretMapValues masks every value of the maps isSecretMapPath names in
// the raw config text.
func maskSecretMapValues(content string) string {
	lines := strings.Split(content, "\n")
	pos, _ := yamlPositions(lines)
	for i, line := range lines {
		if !isSecretMapPath(pos[i].path) {
			continue
		}
		if head, _, val, ok := yamlKeyValue(line); ok && val != "" {
			lines[i] = head + ": " + secretMask
		}
	}
	return strings.Join(lines, "\n")
}

// unmaskSecretMapValues restores the values maskSecretMapValues masked from the
// on-disk config, each from the same key of the same webhook, domain or location.
func unmaskSecretMapValues(newContent, oldContent string) string {
	return restoreMaskedLines(newContent, oldContent, func(path, _ string) bool { return isSecretMapPath(path) })
}

func maskYAMLValue(content, key string) string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if head, k, _, ok := yamlKeyValue(line); ok && k == key {
			lines[i] = head + ": " + secretMask
		}
	}
	return strings.Join(lines, "\n")
}

func maskYAMLListValue(content, key string) string {
	var result strings.Builder
	inList := false
	keyIndent := 0
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if !inList {
			if strings.HasPrefix(trimmed, key+":") {
				idx := strings.Index(line, key+":")
				rest := strings.TrimSpace(line[idx+len(key)+1:])
				if rest == "" {
					inList = true
					keyIndent = idx
					result.WriteString(line)
				} else {
					result.WriteString(line[:idx] + key + `: "********"`)
				}
				result.WriteByte('\n')
				continue
			}
			result.WriteString(line)
			result.WriteByte('\n')
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if trimmed != "" && indent >= keyIndent && strings.HasPrefix(trimmed, "-") {
			result.WriteString(line[:indent] + `- "********"`)
			result.WriteByte('\n')
			continue
		}
		inList = false
		result.WriteString(line)
		result.WriteByte('\n')
	}
	return strings.TrimSuffix(result.String(), "\n")
}

func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "****"
	}
	return "****" + s[len(s)-4:]
}

// withDNSCredential returns a copy of creds with name set to value (removed
// when value is empty). It copies because the caller holds a pre-update copy of
// the config for rollback and a shared map would be changed under it.
func withDNSCredential(creds map[string]string, name, value string) map[string]string {
	out := make(map[string]string, len(creds)+1)
	for k, v := range creds {
		out[k] = v
	}
	if value == "" {
		delete(out, name)
	} else {
		out[name] = value
	}
	return out
}

// route53Credential returns the credential in use: the name the DNS code reads,
// else the panel's own name for it.
func route53Credential(creds map[string]string, used, panel string) string {
	if v := creds[used]; v != "" {
		return v
	}
	return creds[panel]
}

// isSettingsSecretKey reports panel setting keys that SettingsGet returns masked.
func isSettingsSecretKey(key string) bool {
	switch key {
	case "global.admin.api_key",
		"global.admin.pin_code",
		"global.admin.oauth.google_client_secret",
		"global.admin.oauth.github_client_secret",
		"global.cache.purge_key",
		"global.alerting.webhook_url",
		"global.alerting.slack_url",
		"global.alerting.telegram_token",
		"global.alerting.email_password",
		"global.backup.s3.access_key",
		"global.backup.s3.secret_key",
		"global.backup.sftp.password",
		"global.acme.dns_credentials.api_token",
		"global.acme.dns_credentials.api_key",
		"global.acme.dns_credentials.access_key_id",
		"global.acme.dns_credentials.secret_access_key":
		return true
	default:
		return false
	}
}

// isMaskedSecretValue matches maskSecret output and the raw-editor "********" mask.
func isMaskedSecretValue(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if s == "********" || s == `"********"` {
		return true
	}
	if s == "****" {
		return true
	}
	return strings.HasPrefix(s, "****") && len(s) >= 4 && len(s) <= 8
}

// intOrDefault returns *p or def when p is nil (autoblock pointer thresholds:
// nil means "use the default"; an explicit 0 means "disabled").
func intOrDefault(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

// intPtrVal boxes an int for the optional autoblock threshold fields.
func intPtrVal(v int) *int { return &v }

// splitListField turns a panel textarea (one entry per line, optional commas)
// into a string slice for YAML list fields like trusted_proxies / whitelist.
func splitListField(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, part := range strings.Split(line, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}
