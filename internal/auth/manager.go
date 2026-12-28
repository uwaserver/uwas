// Package auth provides multi-user authentication and authorization.
// Supports admin, reseller, and user roles with scoped permissions.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/uwaserver/uwas/internal/config"
)

// Role represents a user role with specific permissions.
type Role string

const (
	RoleAdmin    Role = "admin"
	RoleReseller Role = "reseller"
	RoleUser     Role = "user"
)

// BcryptCost is the bcrypt hash cost used for password hashing.
// Cost 14 (~1.6s on a Ryzen 9-class CPU) provides strong GPU/ASIC
// resistance while staying acceptable for interactive login. The Go
// default is 10 (~100ms). Previous UWAS releases used cost 12 (~400ms);
// existing hashes at any cost verify correctly via
// bcrypt.CompareHashAndPassword — only new hashes use this value.
const BcryptCost = 14

// testBcryptCost overrides BcryptCost during tests. Set from _test.go
// files (e.g. TestMain) to bcrypt.MinCost to keep the test suite fast
// under race detection. Zero means "use BcryptCost."
var testBcryptCost int64

// getBcryptCost returns the active bcrypt cost: the test override if
// non-zero, otherwise the production BcryptCost.
func getBcryptCost() int {
	if c := atomic.LoadInt64(&testBcryptCost); c > 0 {
		return int(c)
	}
	return BcryptCost
}

// User represents a system user with authentication credentials.
type User struct {
	ID         string    `json:"id"`
	Username   string    `json:"username"`
	Email      string    `json:"email"`
	Password   string    `json:"password_hash,omitempty"` // bcrypt hash
	Role       Role      `json:"role"`
	Domains    []string  `json:"domains,omitempty"`      // For resellers: managed domains
	APIKey     string    `json:"api_key,omitempty"`      // Display prefix only (first 8 chars)
	APIKeyHash string    `json:"api_key_hash,omitempty"` // SHA256 hash of full API key
	FullAPIKey string    `json:"-"`                      // Full key, set only at generation time (not persisted)
	Enabled    bool      `json:"enabled"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	LastLogin  time.Time `json:"last_login,omitempty"`
	EnabledSet bool      `json:"-"`
	EmailSet   bool      `json:"-"` // in UpdateUser: Email applies even when empty

	// lastLoginNanos is the live, lock-free source of truth for LastLogin
	// after the user has been authenticated this process. The LastLogin field
	// holds the last persisted value (used for serialization + tests that read
	// it as a plain field on a cloned User snapshot). Updated by Authenticate;
	// synced back into LastLogin by cloneUser and saveUsers (was P13).
	lastLoginNanos atomic.Int64 `json:"-"`
}

// latestLastLogin returns the most recent login time for u, preferring the
// atomic value (live updates) over the persisted LastLogin field.
func (u *User) latestLastLogin() time.Time {
	if n := u.lastLoginNanos.Load(); n != 0 {
		return time.Unix(0, n)
	}
	return u.LastLogin
}

// Session represents an authenticated session.
type Session struct {
	Token     string    `json:"token"`
	UserID    string    `json:"user_id"`
	Username  string    `json:"username"`
	Role      Role      `json:"role"`
	Domains   []string  `json:"domains,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// PasswordFP fingerprints the password hash the session was issued under.
	// A password change revokes sessions by deleting them and rewriting
	// sessions.json, but that second write is best-effort; with the stale file
	// reloaded (crash between the two writes, failed write) the old token would
	// otherwise be admitted again, so the session checks it against the user
	// (F18000). Empty on sessions written before the field existed.
	PasswordFP string `json:"pw_fp,omitempty"`
}

// passwordFingerprint is a short, non-reversible tag of a stored password hash.
func passwordFingerprint(hash string) string {
	sum := sha256.Sum256([]byte(hash))
	return hex.EncodeToString(sum[:8])
}

// Permission represents a specific action that can be performed.
type Permission string

const (
	PermDomainRead   Permission = "domain:read"
	PermDomainCreate Permission = "domain:create"
	PermDomainUpdate Permission = "domain:update"
	PermDomainDelete Permission = "domain:delete"
	PermUserRead     Permission = "user:read"
	PermUserCreate   Permission = "user:create"
	PermUserUpdate   Permission = "user:update"
	PermUserDelete   Permission = "user:delete"
	PermSystemRead   Permission = "system:read"
	PermSystemConfig Permission = "system:config"
	PermBackupManage Permission = "backup:manage"
	PermCertManage   Permission = "cert:manage"
)

// rolePermissions defines permissions for each role.
var rolePermissions = map[Role][]Permission{
	RoleAdmin: {
		PermDomainRead, PermDomainCreate, PermDomainUpdate, PermDomainDelete,
		PermUserRead, PermUserCreate, PermUserUpdate, PermUserDelete,
		PermSystemRead, PermSystemConfig,
		PermBackupManage, PermCertManage,
	},
	RoleReseller: {
		PermDomainRead, PermDomainCreate, PermDomainUpdate, PermDomainDelete,
		PermUserRead,
		PermSystemRead,
		PermCertManage,
	},
	RoleUser: {
		PermDomainRead,
		PermSystemRead,
	},
}

// Manager handles user authentication and authorization.
type Manager struct {
	mu        sync.RWMutex
	users     map[string]*User // key: username
	usersByID map[string]*User // key: user ID
	// usersByAPIKeyHash maps SHA256(api-key) → user for O(1) lookup in
	// AuthenticateAPIKey. Only populated for users that have an
	// APIKeyHash (legacy plaintext-only users still require the scan
	// fallback). Refs: refactor.md P8.
	usersByAPIKeyHash map[string]*User
	sessions          map[string]*Session // key: token
	// sessionsPersistMu orders sessions.json writes. It is acquired while m.mu
	// is held (read or write) so writes commit in snapshot order (F166).
	sessionsPersistMu sync.Mutex
	// sessionsDirty is set when the last sessions.json write failed.
	sessionsDirty atomic.Bool
	dataDir       string
	apiKeyMu      sync.RWMutex
	apiKey        string // Global admin API key (backward compat)
	jwtSecret     []byte

	// allowLegacyPlaintextKey gates the v0.1 plaintext API-key fallback
	// in AuthenticateAPIKey. Off by default from v0.5; operators with
	// un-rehashed legacy users opt in via the
	// users.allow_legacy_plaintext_api_key config flag and are warned
	// to rotate. Refs: refactor.md A16.
	allowLegacyPlaintextKey atomic.Bool

	// Brute-force protection: tracks failed login attempts per username.
	loginAttemptsMu sync.Mutex
	loginAttempts   map[string][]time.Time // username -> timestamps of failed attempts

	// authGates serializes authentication attempts per username so the lockout
	// check and the failure-count increment around the slow bcrypt compare form
	// one critical section. Sharded by username hash to bound memory (an
	// unbounded per-username map would leak on attacker-supplied usernames).
	authGates [authGateShards]sync.Mutex

	// sessionTTL is the session lifetime; 0 means use the 24h default. Set from
	// global.users.session_ttl via SetSessionTTL.
	// Stored atomically (nanoseconds): reload and settings PUT change it while
	// logins read it (F2170).
	sessionTTL atomic.Int64

	// Background session pruner. Closed by Stop(). Nil when sessionCleanupInterval
	// is 0 (e.g. tests that want full control).
	cleanupDone chan struct{}

	// recordAudit is called with request details when a login attempt fails so
	// failed attempts appear in the audit trail. nil outside HTTP context (tests).
	recordAudit func(r *http.Request, action, detail string, success bool)
}

// SetSessionTTL configures the session lifetime (hours). hours <= 0 is the 24h
// default, also after another value (F73187). Wires up the previously-ignored global.users.session_ttl.
func (m *Manager) SetSessionTTL(hours int) {
	m.sessionTTL.Store(int64(time.Duration(max(hours, 0)) * time.Hour))
}

// SetAuditRecorder configures the callback invoked when a login attempt fails
// so failed attempts appear in the audit trail. Nil outside HTTP context (tests).
func (m *Manager) SetAuditRecorder(fn func(r *http.Request, action, detail string, success bool)) {
	m.recordAudit = fn
}

// sessionLifetime returns the configured session TTL, or 24h if unset.
func (m *Manager) sessionLifetime() time.Duration {
	if ttl := time.Duration(m.sessionTTL.Load()); ttl > 0 {
		return ttl
	}
	return 24 * time.Hour
}

// sessionCleanupInterval is how often the background goroutine sweeps the
// session map for expired entries. One hour is well below the 24h session
// lifetime, so the worst-case leak is ~1h of expired sessions in memory.
const sessionCleanupInterval = 1 * time.Hour

// NewManager creates a new auth manager.
func NewManager(dataDir, globalAPIKey string) (*Manager, error) {
	m := &Manager{
		users:             make(map[string]*User),
		usersByID:         make(map[string]*User),
		usersByAPIKeyHash: make(map[string]*User),
		sessions:          make(map[string]*Session),
		loginAttempts:     make(map[string][]time.Time),
		dataDir:           dataDir,
		apiKey:            globalAPIKey,
		cleanupDone:       make(chan struct{}),
	}
	if err := m.loadOrCreateJWTSecret(); err != nil {
		return nil, fmt.Errorf("auth: jwt secret init: %w", err)
	}
	if err := m.loadUsers(); err != nil {
		return nil, fmt.Errorf("auth: load users: %w", err)
	}
	m.loadSessions()
	go m.sessionCleanupLoop()
	return m, nil
}

// SetAllowLegacyPlaintextKey toggles the legacy plaintext API-key
// fallback path. The flag is read inside AuthenticateAPIKey on every
// admin/MCP request, so it is stored as an atomic.Bool to allow live
// reload without coordinating with auth-side locks.
func (m *Manager) SetAllowLegacyPlaintextKey(allow bool) {
	m.allowLegacyPlaintextKey.Store(allow)
}

// Stop signals the background session-cleanup goroutine to exit. Safe to
// call multiple times. If never called, the goroutine simply lives until
// the process exits.
func (m *Manager) Stop() {
	if m.cleanupDone == nil {
		return
	}
	select {
	case <-m.cleanupDone:
		// already closed
	default:
		close(m.cleanupDone)
	}
}

// sessionCleanupLoop wakes every sessionCleanupInterval and removes
// expired sessions from memory and disk plus stale brute-force login
// attempt entries. Without this, both maps would grow unbounded over
// time (sessions: expired entries never pruned on write; loginAttempts:
// every distinct attacker-supplied username keeps an empty slice
// forever).
func (m *Manager) sessionCleanupLoop() {
	t := time.NewTicker(sessionCleanupInterval)
	defer t.Stop()
	for {
		select {
		case <-m.cleanupDone:
			return
		case <-t.C:
			m.CleanupSessions()
			m.cleanupLoginAttempts()
		}
	}
}

// cleanupLoginAttempts deletes loginAttempts entries whose timestamps
// have all aged out of the lockout window. Counterpart to isLockedOut,
// which trims a single user's slice but never removes the map key.
func (m *Manager) cleanupLoginAttempts() {
	m.loginAttemptsMu.Lock()
	defer m.loginAttemptsMu.Unlock()
	cutoff := time.Now().Add(-loginLockoutWindow)
	for username, attempts := range m.loginAttempts {
		stillRecent := false
		for _, t := range attempts {
			if t.After(cutoff) {
				stillRecent = true
				break
			}
		}
		if !stillRecent {
			delete(m.loginAttempts, username)
		}
	}
}

const (
	maxLoginAttempts   = 5
	loginLockoutWindow = 15 * time.Minute
	authGateShards     = 256
)

// authGateFor returns the per-username serialization mutex. Collisions across
// the shard set only add harmless extra serialization (which also slows
// brute-forcing), never correctness issues.
func (m *Manager) authGateFor(username string) *sync.Mutex {
	var h uint32 = 2166136261 // FNV-1a 32-bit
	for i := 0; i < len(username); i++ {
		h ^= uint32(username[i])
		h *= 16777619
	}
	return &m.authGates[h%authGateShards]
}

// isLockedOut returns true if the username has exceeded maxLoginAttempts
// failed attempts within loginLockoutWindow.
func (m *Manager) isLockedOut(username string) bool {
	m.loginAttemptsMu.Lock()
	defer m.loginAttemptsMu.Unlock()
	now := time.Now()
	cutoff := now.Add(-loginLockoutWindow)
	attempts := m.loginAttempts[username]
	var recent []time.Time
	for _, t := range attempts {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	m.loginAttempts[username] = recent
	return len(recent) >= maxLoginAttempts
}

// recordFailedAttempt records a failed login attempt for the username.
func (m *Manager) recordFailedAttempt(username string) {
	m.loginAttemptsMu.Lock()
	defer m.loginAttemptsMu.Unlock()
	m.loginAttempts[username] = append(m.loginAttempts[username], time.Now())
}

// clearFailedAttempts clears failed login attempts for the username.
func (m *Manager) clearFailedAttempts(username string) {
	m.loginAttemptsMu.Lock()
	defer m.loginAttemptsMu.Unlock()
	delete(m.loginAttempts, username)
}

// CreateUser creates a new user.
func (m *Manager) CreateUser(username, email, password string, role Role, domains []string) (*User, error) {
	if username == "" || password == "" {
		return nil, errors.New("username and password required")
	}

	if !isValidRole(role) {
		return nil, errors.New("invalid role")
	}

	// Validate username (alphanumeric, underscore, hyphen)
	if !isValidUsername(username) {
		return nil, errors.New("invalid username format")
	}

	// bcrypt runs without m.mu: the manager-wide lock held across it stalled
	// every session and API-key check for the whole hash (F19200).
	if m.userExists(username) {
		return nil, errors.New("user already exists")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createUserLocked(username, email, hash, role, domains)
}

// userExists reports whether username is taken, so callers can skip the bcrypt
// hash of a request that will be refused.
func (m *Manager) userExists(username string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, exists := m.users[username]
	return exists
}

func hashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), getBcryptCost())
	if err != nil {
		return "", fmt.Errorf("failed to hash password: %w", err)
	}
	return string(hash), nil
}

// CreateFirstAdmin atomically creates the first admin during bootstrap. The
// "no users yet" check and the insert happen under one lock, so two concurrent
// first-run requests can't both create an admin (VULN-027 TOCTOU).
func (m *Manager) CreateFirstAdmin(username, email, password string) (*User, error) {
	if username == "" || password == "" {
		return nil, errors.New("username and password required")
	}
	if !isValidUsername(username) {
		return nil, errors.New("invalid username format")
	}

	m.mu.RLock()
	done := len(m.users) != 0
	m.mu.RUnlock()
	if done {
		return nil, errors.New("bootstrap is already complete")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.users) != 0 {
		return nil, errors.New("bootstrap is already complete")
	}
	return m.createUserLocked(username, email, hash, RoleAdmin, nil)
}

// createUserLocked builds and persists a user from an already bcrypt-hashed
// password. m.mu must be held.
func (m *Manager) createUserLocked(username, email, hash string, role Role, domains []string) (*User, error) {
	if _, exists := m.users[username]; exists {
		return nil, errors.New("user already exists")
	}

	// Generate API key
	apiKey, err := generateAPIKey()
	if err != nil {
		return nil, fmt.Errorf("generate API key: %w", err)
	}
	apiKeyPrefix := apiKey
	if len(apiKeyPrefix) > 8 {
		apiKeyPrefix = apiKeyPrefix[:8]
	}

	userID, err := generateID()
	if err != nil {
		return nil, fmt.Errorf("generate user ID: %w", err)
	}

	user := &User{
		ID:         userID,
		Username:   username,
		Email:      email,
		Password:   hash,
		Role:       role,
		Domains:    append([]string(nil), domains...),
		APIKey:     apiKeyPrefix,
		APIKeyHash: hashAPIKey(apiKey),
		FullAPIKey: apiKey,
		Enabled:    true,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}

	m.users[username] = user
	m.usersByID[user.ID] = user
	if user.APIKeyHash != "" {
		m.usersByAPIKeyHash[user.APIKeyHash] = user
	}
	if err := m.saveUsers(); err != nil {
		delete(m.users, username)
		delete(m.usersByID, user.ID)
		delete(m.usersByAPIKeyHash, user.APIKeyHash)
		return nil, fmt.Errorf("persist user: %w", err)
	}

	return cloneUser(user), nil
}

// decoyHash is a valid bcrypt hash (computed once, at DefaultCost) used to
// equalize the timing of the "user does not exist" path with a real password
// compare — otherwise the missing-user early return is measurably faster and
// leaks which usernames exist (VULN-025).
var decoyHash = sync.OnceValue(func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("uwas-timing-equalizer-decoy"), getBcryptCost())
	return h
})

// lockoutKey scopes brute-force lockout to (username, IP) so a flood from one
// IP can't lock a legitimate operator out from another IP (targeted-lockout
// DoS), while still capping per-source guessing. Distributed (many-IP) brute
// force is covered by the minimum-password-length policy. An empty IP falls
// back to a username-only key (callers that don't supply a client IP).
func lockoutKey(username, clientIP string) string {
	if clientIP == "" {
		return username
	}
	return username + "|" + lockoutClientKey(clientIP)
}

// lockoutClientKey is the client identity a lockout counts against. An IPv6
// subscriber owns at least a /64, so keying on the full address would let one
// client rotate the low 64 bits per attempt and never reach the threshold
// (F38000); v6 addresses are therefore keyed by /64, matching the HTTP-level
// failure limiter (F10700). IPv4 and IPv4-mapped spellings share one key, a
// zone suffix is ignored, and anything that is not an IP is returned unchanged.
func lockoutClientKey(ip string) string {
	if i := strings.IndexByte(ip, '%'); i >= 0 {
		ip = ip[:i]
	}
	p := net.ParseIP(ip)
	if p == nil {
		return ip
	}
	if p4 := p.To4(); p4 != nil {
		return p4.String()
	}
	return p.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// Authenticate validates credentials and returns a session. Prefer
// AuthenticateFrom so brute-force lockout is scoped per (username, IP).
func (m *Manager) Authenticate(username, password string) (*Session, error) {
	return m.AuthenticateFrom(username, password, "")
}

// AuthenticateFrom validates credentials, scoping brute-force lockout to the
// supplied client IP (see lockoutKey).
func (m *Manager) AuthenticateFrom(username, password, clientIP string) (*Session, error) {
	return m.AuthenticateFromRequest(nil, username, password, clientIP)
}

// ErrTooManyAttempts: the account is locked for this client for a while,
// whatever password it gives.
var ErrTooManyAttempts = errors.New("too many failed attempts; try again later")

// ErrNotStored: a change is in effect but could not be written to disk, so the
// next restart undoes it.
var ErrNotStored = errors.New("persist user")

// AuthenticateFromRequest is AuthenticateFrom for HTTP callers: r is handed to
// the audit recorder so a failed-login entry carries the client's source IP,
// like the successful-login entry does (F1900). r may be nil.
func (m *Manager) AuthenticateFromRequest(r *http.Request, username, password, clientIP string) (*Session, error) {
	lockKey := lockoutKey(username, clientIP)

	// Serialize attempts for this (username, IP) so the lockout check below and
	// the failure increment after the bcrypt compare are atomic together —
	// without this, a concurrent burst all passes isLockedOut before any records
	// a failure, admitting more than maxLoginAttempts tries.
	gate := m.authGateFor(lockKey)
	gate.Lock()
	defer gate.Unlock()

	if m.isLockedOut(lockKey) {
		return nil, ErrTooManyAttempts
	}

	m.mu.RLock()
	user, exists := m.users[username]
	if !exists {
		m.mu.RUnlock()
		// Spend the same bcrypt time as the real path to avoid leaking, via
		// response timing, whether the username exists.
		_ = bcrypt.CompareHashAndPassword(decoyHash(), []byte(password))
		m.recordFailedAttempt(lockKey)
		if m.recordAudit != nil {
			m.recordAudit(r, "auth.login.failed", "user="+username+": invalid credentials (user not found)", false)
		}
		return nil, errors.New("invalid credentials")
	}
	// Snapshot fields under the lock to avoid racing with UpdateUser.
	enabled := user.Enabled
	passwordHash := user.Password
	userID := user.ID
	role := user.Role
	domains := make([]string, len(user.Domains))
	copy(domains, user.Domains)
	m.mu.RUnlock()

	if !enabled {
		// Same bcrypt time as the enabled path, or a disabled account answers
		// orders of magnitude faster and its existence leaks (F10400).
		_ = bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password))
		m.recordFailedAttempt(lockKey)
		if m.recordAudit != nil {
			m.recordAudit(r, "auth.login.failed", "user="+username+": user disabled", false)
		}
		return nil, errors.New("user disabled")
	}

	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)); err != nil {
		m.recordFailedAttempt(lockKey)
		if m.recordAudit != nil {
			m.recordAudit(r, "auth.login.failed", "user="+username+": wrong password", false)
		}
		return nil, errors.New("invalid credentials")
	}

	m.clearFailedAttempts(lockKey)

	token, err := generateToken()
	if err != nil {
		return nil, fmt.Errorf("generate session token: %w", err)
	}

	session := &Session{
		Token:     token,
		UserID:    userID,
		Username:  username,
		Role:      role,
		Domains:   domains,
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(m.sessionLifetime()),

		PasswordFP: passwordFingerprint(passwordHash),
	}

	m.mu.Lock()
	// User mutations can revoke credentials while bcrypt runs without m.mu.
	// Recheck under the session-insertion lock so revocation cannot be bypassed.
	current, exists := m.users[username]
	if !exists || current != user || !current.Enabled || current.Password != passwordHash {
		m.mu.Unlock()
		return nil, errors.New("invalid credentials")
	}
	// The atomic value is preferred by latestLastLogin and persisted by saveUsers.
	user.lastLoginNanos.Store(time.Now().UnixNano())
	m.sessions[session.Token] = session
	m.evictOldestSessionsLocked(userID, maxSessionsPerUser)
	m.mu.Unlock()
	m.saveSessions()

	return cloneSession(session), nil
}

// maxSessionsPerUser bounds the live sessions one account may hold. Each login
// rewrites and fsyncs the whole of sessions.json, so an account looping on
// login grew the file and the cost of every later login without limit (F18401).
// Generous enough for every browser and device a person uses.
const maxSessionsPerUser = 50

// evictOldestSessionsLocked drops the user's oldest sessions beyond limit.
// Caller holds m.mu.
func (m *Manager) evictOldestSessionsLocked(userID string, limit int) {
	for {
		count := 0
		var oldest *Session
		for _, s := range m.sessions {
			if s.UserID != userID {
				continue
			}
			count++
			if oldest == nil || s.CreatedAt.Before(oldest.CreatedAt) {
				oldest = s
			}
		}
		if count <= limit || oldest == nil {
			return
		}
		delete(m.sessions, oldest.Token)
	}
}

// SetGlobalAPIKey replaces the global admin API key. The manager captured it
// at construction, so a rotated global.admin.api_key kept authenticating the
// old key (and rejected the new one) until restart (F2141).
func (m *Manager) SetGlobalAPIKey(key string) {
	m.apiKeyMu.Lock()
	m.apiKey = key
	m.apiKeyMu.Unlock()
}

// AuthenticateAPIKey validates an API key and returns the user.
func (m *Manager) AuthenticateAPIKey(key string) (*User, error) {
	m.apiKeyMu.RLock()
	globalKey := m.apiKey
	m.apiKeyMu.RUnlock()
	// Check global API key first (backward compatibility)
	if globalKey != "" && subtle.ConstantTimeCompare([]byte(key), []byte(globalKey)) == 1 {
		return &User{
			ID:       "admin",
			Username: "admin",
			Role:     RoleAdmin,
			Enabled:  true,
		}, nil
	}

	// Hash the incoming key for comparison
	keyHash := hashAPIKey(key)

	// Check per-user API keys
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Fast path: O(1) lookup via secondary index. Covers every user
	// authenticated under the current SHA256-hash scheme.
	if user, ok := m.usersByAPIKeyHash[keyHash]; ok && user.Enabled {
		// Re-verify under ConstantTimeCompare to keep equal-length compare
		// semantics; the map probe itself is short-circuiting, but the
		// SHA256 input that produced the key is already the secret.
		if subtle.ConstantTimeCompare([]byte(keyHash), []byte(user.APIKeyHash)) == 1 {
			return cloneUser(user), nil
		}
	}

	// Backward compatibility: scan only legacy plaintext entries that have
	// not yet been rehashed. Gated by the
	// users.allow_legacy_plaintext_api_key config flag (off by default
	// from v0.5; planned for removal). Operators with un-rotated keys
	// must opt in and rotate before the flag stays off.
	// Refs: refactor.md A16.
	if m.allowLegacyPlaintextKey.Load() {
		for _, user := range m.users {
			if !user.Enabled || user.APIKeyHash != "" || user.APIKey == "" {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(key), []byte(user.APIKey)) == 1 {
				slog.Warn("API key authenticated via legacy plaintext comparison; users.allow_legacy_plaintext_api_key is on, rotate keys and disable",
					"user", user.Username)
				return cloneUser(user), nil
			}
		}
	}

	return nil, errors.New("invalid API key")
}

// ValidateSession checks if a session token is valid.
func (m *Manager) ValidateSession(token string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	session, exists := m.sessions[token]
	if !exists {
		return nil, errors.New("invalid session")
	}

	if time.Now().After(session.ExpiresAt) {
		delete(m.sessions, token)
		return nil, errors.New("session expired")
	}

	// The user must still be there, enabled and on the password the session
	// was issued under. Revocation is also done by deleting the session, but
	// sessions.json is rewritten after users.json and without reporting errors,
	// so a restart can bring a revoked token back; the user record, which was
	// saved first, is the authority (F18000).
	user := m.usersByID[session.UserID]
	if user == nil || !user.Enabled ||
		(session.PasswordFP != "" && session.PasswordFP != passwordFingerprint(user.Password)) {
		delete(m.sessions, token)
		return nil, errors.New("invalid session")
	}

	return cloneSession(session), nil
}

// Logout invalidates a session.
func (m *Manager) Logout(token string) {
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
	m.saveSessions()
}

// HasPermission checks if a user has a specific permission.
func (m *Manager) HasPermission(role Role, perm Permission) bool {
	perms, exists := rolePermissions[role]
	if !exists {
		return false
	}

	for _, p := range perms {
		if p == perm {
			return true
		}
	}
	return false
}

// CanManageDomain checks if a user can manage a specific domain.
func (m *Manager) CanManageDomain(user *User, domain string) bool {
	if user.Role == RoleAdmin {
		return true
	}

	// Resellers can only manage their assigned domains. A host has several
	// spellings on the wire (case, a trailing dot, "bücher.example" and its
	// punycode form "xn--bcher-kva.example"), so compare the canonical form: an
	// assignment written one way must not stop its owner managing the same
	// name written another (F13100).
	want := config.CanonicalHost(domain)
	for _, d := range user.Domains {
		if d == domain || (want != "" && config.CanonicalHost(d) == want) {
			return true
		}
	}
	return false
}

// GetUser returns a user by username.
func (m *Manager) GetUser(username string) (*User, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	user, exists := m.users[username]
	if !exists {
		return nil, false
	}
	return cloneUser(user), true
}

// GetUserByID returns a user by ID.
func (m *Manager) GetUserByID(id string) (*User, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	user, exists := m.usersByID[id]
	if !exists {
		return nil, false
	}
	return cloneUser(user), true
}

// ListUsers returns all users, sorted by name: map order made the rows of the
// Admin Users page change places on every refresh (F73254).
func (m *Manager) ListUsers() []*User {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make([]*User, 0, len(m.users))
	for _, user := range m.users {
		result = append(result, cloneUser(user))
	}
	slices.SortFunc(result, func(a, b *User) int { return strings.Compare(a.Username, b.Username) })
	return result
}

var (
	// ErrUserNotFound is returned when the named user does not exist.
	ErrUserNotFound = errors.New("user not found")
	// ErrLastAdmin is returned for a change that would leave no enabled admin.
	ErrLastAdmin = errors.New("cannot disable or delete the last enabled admin")
)

// otherEnabledAdminLocked reports whether an enabled admin other than skip
// exists. Caller holds m.mu.
func (m *Manager) otherEnabledAdminLocked(skip *User) bool {
	for _, u := range m.users {
		if u != skip && u.Role == RoleAdmin && u.Enabled {
			return true
		}
	}
	return false
}

// UpdateUser updates a user.
func (m *Manager) UpdateUser(username string, updates *User) error {
	return m.updateUser(username, updates, false)
}

// UpdateUserKeepAdmin is UpdateUser that refuses, under the manager lock, a
// change that would disable the last enabled admin.
func (m *Manager) UpdateUserKeepAdmin(username string, updates *User) error {
	return m.updateUser(username, updates, true)
}

func (m *Manager) updateUser(username string, updates *User, keepAdmin bool) error {
	// bcrypt runs without m.mu (F19200); see CreateUser.
	var newHash string
	if updates.Password != "" && m.userExists(username) {
		var err error
		if newHash, err = hashPassword(updates.Password); err != nil {
			return err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	user, exists := m.users[username]
	if !exists {
		return ErrUserNotFound
	}
	disabling := updates.EnabledSet && !updates.Enabled
	demoting := updates.Role != "" && isValidRole(updates.Role) && updates.Role != RoleAdmin
	if keepAdmin && (disabling || demoting) && user.Role == RoleAdmin && user.Enabled &&
		!m.otherEnabledAdminLocked(user) {
		return ErrLastAdmin
	}

	if updates.Email != "" || updates.EmailSet {
		user.Email = updates.Email
	}
	if updates.Password != "" {
		if newHash == "" {
			// The user appeared after the pre-check above.
			var err error
			if newHash, err = hashPassword(updates.Password); err != nil {
				return err
			}
		}
		user.Password = newHash
	}
	if updates.Role != "" && isValidRole(updates.Role) {
		user.Role = updates.Role
	}
	if updates.Domains != nil {
		user.Domains = append([]string(nil), updates.Domains...)
	}
	if updates.EnabledSet {
		user.Enabled = updates.Enabled
	}

	user.UpdatedAt = time.Now()
	// The change stays live in memory (and sessions are still revoked below),
	// but a failed write is reported: otherwise a disable or password reset
	// would silently be undone by the next restart.
	saveErr := m.saveUsers()

	// MEDIUM-9: invalidate sessions on password change or disable
	if updates.Password != "" || (updates.EnabledSet && !updates.Enabled) {
		m.invalidateUserSessionsLocked(user.ID)
	}
	if saveErr != nil {
		return fmt.Errorf("persist user: %w", saveErr)
	}
	return nil
}

// RenameDomain replaces the assignment of the domain from by to for every user
// that has it.
func (m *Manager) RenameDomain(from, to string) error {
	old := config.CanonicalHost(from)
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for _, user := range m.users {
		// A fresh slice: copies of the user handed out share the old one.
		domains := make([]string, 0, len(user.Domains))
		has := false
		for _, d := range user.Domains {
			if d == from || (old != "" && config.CanonicalHost(d) == old) {
				d, has = to, true
			}
			if !slices.Contains(domains, d) {
				domains = append(domains, d)
			}
		}
		if has {
			user.Domains, user.UpdatedAt, changed = domains, time.Now(), true
		}
	}
	if !changed {
		return nil
	}
	return m.saveUsers()
}

// invalidateUserSessionsLocked removes all sessions for a user.
// Must be called with m.mu held. Persists to disk before returning.
func (m *Manager) invalidateUserSessionsLocked(userID string) {
	changed := false
	for token, session := range m.sessions {
		if session.UserID == userID {
			delete(m.sessions, token)
			changed = true
		}
	}
	if changed {
		m.saveSessionsLocked()
	}
}

func cloneSession(session *Session) *Session {
	copySession := *session
	copySession.Domains = append([]string(nil), session.Domains...)
	return &copySession
}

func cloneUser(user *User) *User {
	if user == nil {
		return nil
	}
	// Build the snapshot field-by-field rather than via struct copy because
	// User now contains sync/atomic.Int64 which go vet flags as noCopy.
	// The cloned LastLogin reflects the latest atomic value so observers see
	// in-process Authenticate updates that haven't been persisted yet.
	copyUser := &User{
		ID:         user.ID,
		Username:   user.Username,
		Email:      user.Email,
		Password:   user.Password,
		Role:       user.Role,
		APIKey:     user.APIKey,
		APIKeyHash: user.APIKeyHash,
		FullAPIKey: user.FullAPIKey,
		Enabled:    user.Enabled,
		CreatedAt:  user.CreatedAt,
		UpdatedAt:  user.UpdatedAt,
		LastLogin:  user.latestLastLogin(),
	}
	if user.Domains != nil {
		copyUser.Domains = append([]string(nil), user.Domains...)
	}
	return copyUser
}

// DeleteUser deletes a user.
func (m *Manager) DeleteUser(username string) error {
	return m.deleteUser(username, false)
}

// DeleteUserKeepAdmin is DeleteUser that refuses, under the manager lock, to
// remove the last enabled admin.
func (m *Manager) DeleteUserKeepAdmin(username string) error {
	return m.deleteUser(username, true)
}

func (m *Manager) deleteUser(username string, keepAdmin bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	user, exists := m.users[username]
	if !exists {
		return ErrUserNotFound
	}
	if keepAdmin && user.Role == RoleAdmin && user.Enabled && !m.otherEnabledAdminLocked(user) {
		return ErrLastAdmin
	}

	delete(m.users, username)
	delete(m.usersByID, user.ID)
	if user.APIKeyHash != "" {
		delete(m.usersByAPIKeyHash, user.APIKeyHash)
	}
	saveErr := m.saveUsers()
	m.invalidateUserSessionsLocked(user.ID)
	if saveErr != nil {
		return fmt.Errorf("persist user: %w", saveErr)
	}
	return nil
}

// RegenerateAPIKey generates a new API key for a user.
// Returns the full key (shown once to the caller).
func (m *Manager) RegenerateAPIKey(username string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	user, exists := m.users[username]
	if !exists {
		return "", ErrUserNotFound
	}

	apiKey, err := generateAPIKey()
	if err != nil {
		return "", fmt.Errorf("generate API key: %w", err)
	}
	apiKeyPrefix := apiKey
	if len(apiKeyPrefix) > 8 {
		apiKeyPrefix = apiKeyPrefix[:8]
	}

	// Rotate the secondary index entry: drop the old hash mapping (if any)
	// before installing the new one so a regenerated key cannot collide
	// with a stale entry left over from this user.
	oldPrefix, oldHash := user.APIKey, user.APIKeyHash
	if user.APIKeyHash != "" {
		delete(m.usersByAPIKeyHash, user.APIKeyHash)
	}
	user.APIKey = apiKeyPrefix
	user.APIKeyHash = hashAPIKey(apiKey)
	m.usersByAPIKeyHash[user.APIKeyHash] = user
	user.UpdatedAt = time.Now()
	if err := m.saveUsers(); err != nil {
		// Roll back: handing out a key that is gone after a restart (while the
		// old one is revoked in memory) would lock the user out.
		delete(m.usersByAPIKeyHash, user.APIKeyHash)
		user.APIKey, user.APIKeyHash = oldPrefix, oldHash
		if oldHash != "" {
			m.usersByAPIKeyHash[oldHash] = user
		}
		return "", fmt.Errorf("persist user: %w", err)
	}

	return apiKey, nil
}

// VerifyPassword reports whether password is the user's current password. It
// is the "prove you still know it" check for sensitive actions on one's own
// account (replacing the API key), throttled in the same bucket as
// ChangePassword so the two cannot be used to multiply password guesses, and
// run outside m.mu like the bcrypt work in ChangePassword (F1871).
func (m *Manager) VerifyPassword(username, password string) error {
	lockKey := "\x00chpw|" + username
	gate := m.authGateFor(lockKey)
	gate.Lock()
	defer gate.Unlock()
	if m.isLockedOut(lockKey) {
		return ErrTooManyAttempts
	}

	m.mu.RLock()
	user, exists := m.users[username]
	var hash string
	var enabled bool
	if exists {
		hash = user.Password
		enabled = user.Enabled
	}
	m.mu.RUnlock()
	if !exists {
		return errors.New("user not found")
	}
	if !enabled {
		return errors.New("account disabled")
	}

	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		m.recordFailedAttempt(lockKey)
		return errors.New("invalid current password")
	}
	m.clearFailedAttempts(lockKey)
	return nil
}

// ChangePassword changes a user's password (requires current password).
//
// Wrong current passwords are throttled like failed logins (F1872) and both
// bcrypt operations run outside m.mu (F1871): holding the manager-wide lock
// across them let one wrong attempt stall every session and API-key check.
func (m *Manager) ChangePassword(username, currentPassword, newPassword string) error {
	// NUL cannot appear in a username or IP, so this never shares a lockout
	// bucket with logins.
	lockKey := "\x00chpw|" + username
	gate := m.authGateFor(lockKey)
	gate.Lock()
	defer gate.Unlock()
	if m.isLockedOut(lockKey) {
		return ErrTooManyAttempts
	}

	m.mu.RLock()
	user, exists := m.users[username]
	var oldHash string
	var enabled bool
	if exists {
		oldHash = user.Password
		enabled = user.Enabled
	}
	m.mu.RUnlock()
	if !exists {
		return errors.New("user not found")
	}
	if !enabled {
		return errors.New("account disabled")
	}

	if err := bcrypt.CompareHashAndPassword([]byte(oldHash), []byte(currentPassword)); err != nil {
		m.recordFailedAttempt(lockKey)
		return errors.New("invalid current password")
	}
	m.clearFailedAttempts(lockKey)

	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), getBcryptCost())
	if err != nil {
		return fmt.Errorf("failed to hash password: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// The user may have been deleted, disabled, or had the password changed
	// while bcrypt ran without m.mu; do not overwrite that with a change
	// authorised against the old hash (F72709).
	if current, ok := m.users[username]; !ok || current != user || !current.Enabled || current.Password != oldHash {
		if current, ok := m.users[username]; ok && current == user && !current.Enabled {
			return errors.New("account disabled")
		}
		return errors.New("invalid current password")
	}
	user.Password = string(hash)
	user.UpdatedAt = time.Now()
	saveErr := m.saveUsers()
	m.invalidateUserSessionsLocked(user.ID)
	if saveErr != nil {
		return fmt.Errorf("%w: %w", ErrNotStored, saveErr)
	}
	return nil
}

// CleanupSessions removes expired sessions.
func (m *Manager) CleanupSessions() {
	m.mu.Lock()
	changed := false
	now := time.Now()
	for token, session := range m.sessions {
		if now.After(session.ExpiresAt) {
			delete(m.sessions, token)
			changed = true
		}
	}
	m.mu.Unlock()
	if changed || m.sessionsDirty.Load() {
		m.saveSessions()
	}
}

// loadUsers loads users from disk. A missing file means a fresh install; any
// other read or parse failure is returned so the manager fails closed instead
// of starting with no users (which would reopen first-admin bootstrap).
func (m *Manager) loadUsers() error {
	file := m.usersFile()
	if file == "" {
		return nil
	}

	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	var users []*User
	if err := json.Unmarshal(data, &users); err != nil {
		return fmt.Errorf("parse %s: %w", file, err)
	}

	if users == nil {
		return fmt.Errorf("parse %s: expected a user array, got null", file)
	}

	for i, user := range users {
		if user == nil {
			return fmt.Errorf("parse %s: user entry %d is null", file, i)
		}
		m.users[user.Username] = user
		m.usersByID[user.ID] = user
		if user.APIKeyHash != "" {
			m.usersByAPIKeyHash[user.APIKeyHash] = user
		}
	}
	return nil
}

// saveUsers persists users to disk.
func (m *Manager) saveUsers() error {
	file := m.usersFile()
	if file == "" {
		return nil
	}

	// Ensure directory exists (0700: contains credential files)
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	users := make([]*User, 0, len(m.users))
	for _, user := range m.users {
		// Sync live atomic LastLogin into the persisted field so the on-disk
		// JSON reflects in-process authentications.
		if n := user.lastLoginNanos.Load(); n != 0 {
			user.LastLogin = time.Unix(0, n)
		}
		users = append(users, user)
	}

	data, err := json.MarshalIndent(users, "", "  ")
	if err != nil {
		return err
	}
	// Existing mutation callers may use best-effort persistence; account
	// creation propagates the error and rolls back the uncommitted user.
	// Write a temp file and rename so a failed write never tears users.json.
	if err := writeFileAtomic(file, data); err != nil {
		slog.Warn("failed to persist users", "file", file, "error", err)
		return err
	}
	return nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	// Creation mode does not change an existing temp file's permissions.
	if err := f.Chmod(0600); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	// Flush before the rename so a power loss cannot publish a zero-length
	// users.json, which fails to parse and locks every account out.
	if err := syncFile(f); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	syncParentDir(path)
	return nil
}

func (m *Manager) usersFile() string {
	if m.dataDir == "" {
		return ""
	}
	return filepath.Join(m.dataDir, "users.json")
}

func generateID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// Fallback to urandom — only happens on severe OS entropy failure
		f, fErr := os.Open("/dev/urandom")
		if fErr != nil {
			return "", fmt.Errorf("generate ID: %w", fErr)
		}
		defer f.Close()
		if _, fErr := io.ReadFull(f, b); fErr != nil {
			return "", fmt.Errorf("generate ID fallback: %w", fErr)
		}
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

func generateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		f, fErr := os.Open("/dev/urandom")
		if fErr != nil {
			return "", fmt.Errorf("generate token: %w", fErr)
		}
		defer f.Close()
		if _, fErr := io.ReadFull(f, b); fErr != nil {
			return "", fmt.Errorf("generate token fallback: %w", fErr)
		}
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

func generateAPIKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		f, fErr := os.Open("/dev/urandom")
		if fErr != nil {
			return "", fmt.Errorf("generate API key: %w", fErr)
		}
		defer f.Close()
		if _, fErr := io.ReadFull(f, b); fErr != nil {
			return "", fmt.Errorf("generate API key fallback: %w", fErr)
		}
	}
	return "uk_" + base64.URLEncoding.EncodeToString(b), nil
}

// hashAPIKey returns the hex-encoded SHA256 hash of an API key.
func hashAPIKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

func isValidRole(role Role) bool {
	return role == RoleAdmin || role == RoleReseller || role == RoleUser
}

func isValidUsername(username string) bool {
	if len(username) < 3 || len(username) > 32 {
		return false
	}
	for _, c := range username {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// Middleware creates an HTTP middleware for authentication.
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip auth for public endpoints
		if isPublicEndpoint(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		var user *User

		// Try API key first (Authorization: Bearer <key>)
		auth := r.Header.Get("Authorization")
		if strings.HasPrefix(auth, "Bearer ") {
			key := strings.TrimPrefix(auth, "Bearer ")
			if u, err := m.AuthenticateAPIKey(key); err == nil {
				user = u
			}
		}

		// Try session token (X-Session-Token)
		if user == nil {
			if token := r.Header.Get("X-Session-Token"); token != "" {
				if session, err := m.ValidateSession(token); err == nil {
					if u, exists := m.GetUserByID(session.UserID); exists {
						user = u
					}
				}
			}
		}

		if user == nil {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}

		// Store user in context
		ctx := WithUser(r.Context(), user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// isPublicEndpoint returns true for endpoints that don't require authentication.
func isPublicEndpoint(path string) bool {
	public := []string{
		"/api/v1/health",
		"/api/v1/auth/login",
		"/_uwas/dashboard",
	}
	for _, p := range public {
		if hasPathPrefixBoundary(path, p) {
			return true
		}
	}
	return false
}

func hasPathPrefixBoundary(path, prefix string) bool {
	if path == prefix {
		return true
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return strings.HasPrefix(path, prefix+"/")
}

// contextKey is a private type for context keys.
type contextKey int

const userContextKey contextKey = iota

// WithUser adds a user to the context.
func WithUser(ctx context.Context, user *User) context.Context {
	return context.WithValue(ctx, userContextKey, user)
}

// UserFromContext retrieves the user from the context.
func UserFromContext(ctx context.Context) (*User, bool) {
	user, ok := ctx.Value(userContextKey).(*User)
	return user, ok
}
