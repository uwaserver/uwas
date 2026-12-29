// Package webhook provides event-driven webhook delivery system.
// Fires webhooks on domain.add, domain.delete, cert.renewed, backup.completed, etc.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// EventType represents a webhook event type.
type EventType string

const (
	EventDomainAdd       EventType = "domain.add"
	EventDomainDelete    EventType = "domain.delete"
	EventDomainUpdate    EventType = "domain.update"
	EventCertRenewed     EventType = "cert.renewed"
	EventCertExpiry      EventType = "cert.expiry"
	EventBackupCompleted EventType = "backup.completed"
	EventBackupFailed    EventType = "backup.failed"
	EventPHPCrashed      EventType = "php.crashed"
	EventSecurityBlocked EventType = "security.blocked"
	EventCronFailed      EventType = "cron.failed"
	EventLoginSuccess    EventType = "login.success"
	EventLoginFailed     EventType = "login.failed"
	EventTest            EventType = "test"
)

// Event represents a webhook event payload.
type Event struct {
	ID        string    `json:"id"`
	Type      EventType `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Data      any       `json:"data"`
}

// WebhookConfig defines a webhook endpoint configuration.
type WebhookConfig struct {
	URL      string            `json:"url" yaml:"url"`
	Events   []EventType       `json:"events" yaml:"events"`       // empty = all events
	Headers  map[string]string `json:"headers" yaml:"headers"`     // custom headers
	Secret   string            `json:"secret" yaml:"secret"`       // for HMAC signature
	RetryMax int               `json:"retry_max" yaml:"retry_max"` // max retries, default 3
	Timeout  time.Duration     `json:"timeout" yaml:"timeout"`     // default 30s
	Enabled  bool              `json:"enabled" yaml:"enabled"`
}

// Manager handles webhook event delivery.
type Manager struct {
	mu          sync.RWMutex
	webhooks    []WebhookConfig
	client      *http.Client
	queue       chan *queuedEvent
	closed      atomic.Bool
	done        chan struct{} // closed by Close; aborts pending retry backoffs
	dataDir     string
	logger      Logger
	urlSafe     func(string) error
	dialControl func(network, address string, c syscall.RawConn) error
}

// Logger interface for logging.
type Logger interface {
	Debug(msg string, args ...any)
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
}

type queuedEvent struct {
	webhook  WebhookConfig
	event    Event
	attempts int
	// subscribed marks a Fire delivery: it is owed only while the webhook is
	// still registered, enabled and subscribed to the event (F64800).
	subscribed bool
}

var webhookURLSafetyCheck = config.IsWebhookURLSafe

// webhookDialControl validates the IP at dial time (DNS-rebinding protection).
// Tests that target loopback servers set this to nil.
var webhookDialControl = config.SafeDialControl

// NewManager creates a new webhook manager.
func NewManager(dataDir string, logger Logger) *Manager {
	m := &Manager{
		webhooks: make([]WebhookConfig, 0),
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
		queue:       make(chan *queuedEvent, 1000),
		done:        make(chan struct{}),
		dataDir:     dataDir,
		logger:      logger,
		urlSafe:     webhookURLSafetyCheck,
		dialControl: webhookDialControl,
	}

	// Start a pool of delivery workers. A single worker head-of-line blocked all
	// webhooks behind one slow/dead endpoint (each delivery can take up to
	// timeout×(retries+1) plus backoff ≈ 2min), so unrelated events piled up and
	// were eventually dropped at the queue cap. Each delivery is independent (no
	// shared mutable state in deliver), so running several concurrently is safe;
	// cross-event ordering was never guaranteed (retries already reorder).
	for i := 0; i < webhookWorkers; i++ {
		go m.worker()
	}

	// Keep the history path resolved early for future persistence hooks.
	if historyPath := m.historyFile(); historyPath != "" {
		m.logger.Debug("webhook history path", "path", historyPath)
	}

	return m
}

// Close stops the webhook manager worker goroutine.
func (m *Manager) Close() {
	if m.closed.CompareAndSwap(false, true) {
		close(m.queue)
		if m.done != nil {
			close(m.done)
		}
	}
}

// UpdateWebhooks updates the webhook configurations.
func (m *Manager) UpdateWebhooks(configs []WebhookConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.webhooks = slices.Clone(configs)
	for i := range m.webhooks {
		m.webhooks[i].Events = slices.Clone(configs[i].Events)
		m.webhooks[i].Headers = maps.Clone(configs[i].Headers)
	}
}

// Fire sends a webhook event to all matching webhooks.
func (m *Manager) Fire(eventType EventType, data any) {
	if m.closed.Load() {
		return
	}
	event := Event{
		ID:        generateID(),
		Type:      eventType,
		Timestamp: time.Now(),
		Data:      data,
	}

	m.mu.RLock()
	webhooks := make([]WebhookConfig, len(m.webhooks))
	copy(webhooks, m.webhooks)
	m.mu.RUnlock()

	for _, wh := range webhooks {
		if !wh.Enabled {
			continue
		}
		if !matchesEvent(wh.Events, eventType) {
			continue
		}

		qe := &queuedEvent{
			webhook:    wh,
			event:      event,
			attempts:   0,
			subscribed: true,
		}

		m.sendToQueue(qe, string(eventType))
	}
}

// sendToQueue safely sends to the queue, recovering from any panic so the
// manager's event loop is never terminated.  The previous narrow string-type
// filter only caught exact-value 'send on closed channel' panics; Go's closed-
// channel panic is a *errors.errorString (an error interface), not a plain
// string, so the type guard was always failing for the very case it was
// designed to handle.  Any other panic type (error, int, struct, nil) had
// the same effect — the deferred recover re-panicked and crashed the process.
func (m *Manager) sendToQueue(qe *queuedEvent, label string) {
	defer func() {
		if r := recover(); r != nil {
			m.logger.Error("webhook queue send panicked", "label", label, "panic", fmt.Sprintf("%v", r))
		}
	}()
	select {
	case m.queue <- qe:
	default:
		m.logger.Error("webhook queue full, dropping event", "label", label)
	}
}

// FireTo sends a webhook event directly to a specific URL, bypassing subscription matching.
func (m *Manager) FireTo(url string, eventType EventType, data any) {
	if m.closed.Load() {
		return
	}

	// SSRF check
	if err := m.checkURLSafe(url); err != nil {
		m.logger.Warn("webhook SSRF blocked", "url", logURL(url), "error", redactURLError(err))
		return
	}

	event := Event{
		ID:        generateID(),
		Type:      eventType,
		Timestamp: time.Now(),
		Data:      data,
	}

	// Find the webhook config for this URL to get secret/headers, or use defaults
	m.mu.RLock()
	var wh WebhookConfig
	found := false
	for _, w := range m.webhooks {
		if w.URL == url {
			wh = w
			found = true
			break
		}
	}
	m.mu.RUnlock()

	if !found {
		wh = WebhookConfig{URL: url, Enabled: true, RetryMax: 3, Timeout: 30 * time.Second}
	}

	qe := &queuedEvent{webhook: wh, event: event}
	m.sendToQueue(qe, logURL(url))
}

// webhookWorkers is the number of concurrent delivery workers draining the
// queue. Kept modest so a burst of events can't spawn unbounded outbound load.
const webhookWorkers = 8

// worker processes the webhook queue. Several run concurrently (see NewManager).
func (m *Manager) worker() {
	for qe := range m.queue {
		m.deliver(qe)
	}
}

// deliver sends a webhook with retry logic.
func (m *Manager) deliver(qe *queuedEvent) {
	// SSRF check before attempting delivery
	if err := m.checkURLSafe(qe.webhook.URL); err != nil {
		m.logger.Warn("webhook SSRF blocked", "url", logURL(qe.webhook.URL), "error", redactURLError(err))
		return
	}

	maxRetries := qe.webhook.RetryMax
	if maxRetries == 0 {
		maxRetries = 3
	} else if maxRetries < 0 {
		// A negative retry count means "no retries", not "no attempts".
		maxRetries = 0
	}
	maxRetries = webhookMaxRetries(maxRetries)

	timeout := qe.webhook.Timeout
	if timeout <= 0 {
		// A negative timeout (unvalidated YAML) would put the dialer's
		// deadline in the past and fail every attempt; use the default.
		timeout = 30 * time.Second
	}

	// Close stops deliveries outright: an event still queued when Close ran is
	// not attempted, and an attempt in flight is cancelled instead of holding
	// the worker for the full timeout.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if m.done != nil {
		select {
		case <-m.done:
			m.logger.Warn("webhook delivery abandoned: manager closed",
				"event", qe.event.Type,
				"url", logURL(qe.webhook.URL),
			)
			return
		default:
		}
		go func() {
			select {
			case <-m.done:
				cancel()
			case <-ctx.Done():
			}
		}()
	}

	client := &http.Client{
		Timeout: timeout,
		// Re-validate redirect targets so a redirect can't smuggle the delivery
		// to an internal address after the initial URL passed the SSRF check.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Keep net/http's own limit, which a custom CheckRedirect replaces (F73093).
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			// A 301/302/303 turns the POST into a body-less GET; a 2xx from
			// that hop is not a delivery of the event.
			if req.Method != http.MethodPost {
				return errors.New("redirect drops the POST body")
			}
			return m.checkURLSafe(req.URL.String())
		},
	}
	// Validate the IP at dial time to close the DNS-rebinding window.
	if m.dialControl != nil {
		client.Transport = &http.Transport{
			DialContext: (&net.Dialer{
				Timeout: timeout,
				Control: m.dialControl,
			}).DialContext,
		}
	}

	defer client.CloseIdleConnections()

	payload, err := json.Marshal(qe.event)
	if err != nil {
		m.logger.Error("failed to marshal webhook payload", "error", err)
		return
	}

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			// Exponential backoff: 1s, 2s, 4s... Abandoned once the manager
			// is closed so a worker never outlives Close by a long backoff.
			backoff := time.NewTimer(webhookBackoff(attempt))
			select {
			case <-m.done:
				backoff.Stop()
				m.logger.Warn("webhook retries abandoned: manager closed",
					"event", qe.event.Type,
					"url", logURL(qe.webhook.URL),
					"attempt", attempt+1,
				)
				return
			case <-backoff.C:
			}
		}

		// A webhook removed or disabled since Fire must not receive the
		// queued backlog or further retries (F64800).
		if qe.subscribed && !m.stillSubscribed(qe) {
			m.logger.Info("webhook delivery dropped: webhook removed or disabled",
				"event", qe.event.Type,
				"url", logURL(qe.webhook.URL),
				"attempt", attempt+1,
			)
			return
		}

		req, err := http.NewRequestWithContext(ctx, "POST", qe.webhook.URL, bytes.NewReader(payload))
		if err != nil {
			m.logger.Error("failed to create webhook request", "error", err)
			continue
		}

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UWAS-Event", string(qe.event.Type))
		req.Header.Set("X-UWAS-Event-ID", qe.event.ID)
		req.Header.Set("X-UWAS-Attempt", fmt.Sprintf("%d", attempt+1))

		// Add custom headers
		for k, v := range qe.webhook.Headers {
			// net/http sends Request.Host and ignores a Host header (F73730).
			if http.CanonicalHeaderKey(k) == "Host" {
				req.Host = v
				continue
			}
			req.Header.Set(k, v)
		}

		// Add HMAC signature if secret is configured
		if qe.webhook.Secret != "" {
			sig := sign(payload, qe.webhook.Secret)
			req.Header.Set("X-UWAS-Signature", sig)
		}

		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				m.logger.Warn("webhook delivery abandoned: manager closed",
					"event", qe.event.Type,
					"url", logURL(qe.webhook.URL),
					"attempt", attempt+1,
				)
				return
			}
			m.logger.Warn("webhook delivery failed",
				"event", qe.event.Type,
				"url", logURL(qe.webhook.URL),
				"attempt", attempt+1,
				"error", redactURLError(err),
			)
			continue
		}
		resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			m.logger.Debug("webhook delivered",
				"event", qe.event.Type,
				"url", logURL(qe.webhook.URL),
				"attempt", attempt+1,
			)
			return
		}

		m.logger.Warn("webhook returned error status",
			"event", qe.event.Type,
			"url", logURL(qe.webhook.URL),
			"attempt", attempt+1,
			"status", resp.StatusCode,
		)
	}

	m.logger.Error("webhook delivery exhausted all retries",
		"event", qe.event.Type,
		"url", logURL(qe.webhook.URL),
		"retries", maxRetries,
	)
}

// logURL reduces a receiver URL to scheme://host for logging. The path and
// query routinely carry the credential (Slack hook path, ?token=).
func logURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(unparsable url)"
	}
	return u.Scheme + "://" + u.Host
}

// redactURLError drops the request URL that *url.Error prints, keeping the
// operation and the cause.
func redactURLError(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return fmt.Errorf("%s: %w", uerr.Op, uerr.Err)
	}
	return err
}

// stillSubscribed reports whether a registered, enabled webhook with the
// queued event's URL still subscribes to its event type.
func (m *Manager) stillSubscribed(qe *queuedEvent) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, w := range m.webhooks {
		if w.URL == qe.webhook.URL && w.Enabled && matchesEvent(w.Events, qe.event.Type) {
			return true
		}
	}
	return false
}

func (m *Manager) checkURLSafe(url string) error {
	if m.urlSafe != nil {
		return m.urlSafe(url)
	}
	return webhookURLSafetyCheck(url)
}

// matchesEvent checks if an event type matches the configured events.
// Empty events list means match all.
func matchesEvent(configured []EventType, event EventType) bool {
	if len(configured) == 0 {
		return true
	}
	for _, e := range configured {
		if e == event {
			return true
		}
	}
	return false
}

// generateID generates a unique event ID using crypto/rand.
func generateID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// Fallback: should never fail, but keep the server alive.
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

// sign creates an HMAC-SHA256 signature for the payload.
func sign(payload []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// dataDir returns the data directory for persistence.
func (m *Manager) historyFile() string {
	if m.dataDir == "" {
		return ""
	}
	return filepath.Join(m.dataDir, "webhook_history.json")
}

const (
	// maxWebhookBackoff caps the doubling retry delay. Uncapped, attempt 20
	// waited ~6 days, attempt 40 overflowed to a negative delay and 64+ to
	// zero, turning a large retry_max into a hot retry loop (F2470).
	maxWebhookBackoff = time.Minute
	// maxWebhookRetries bounds retry_max, which the API and config only
	// reject when negative; a dead endpoint would otherwise pin one of the
	// few delivery workers indefinitely.
	maxWebhookRetries = 10
)

// webhookBackoff is the delay before retry number attempt (1-based): 1s, 2s,
// 4s... capped at maxWebhookBackoff.
func webhookBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 7 { // 1<<6 s = 64s already exceeds the cap
		return maxWebhookBackoff
	}
	if d := time.Duration(1<<uint(attempt-1)) * time.Second; d < maxWebhookBackoff {
		return d
	}
	return maxWebhookBackoff
}

// webhookMaxRetries clamps a configured retry count to maxWebhookRetries.
func webhookMaxRetries(n int) int {
	if n > maxWebhookRetries {
		return maxWebhookRetries
	}
	return n
}
