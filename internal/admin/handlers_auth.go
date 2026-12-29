package admin

import (
	crand "crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/admin/authmw"
	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/serverip"
	"github.com/uwaserver/uwas/internal/siteuser"
	"github.com/uwaserver/uwas/internal/webhook"
)

type authTicket struct {
	token       string    // the real session token or API key
	created     time.Time // when the ticket was issued
	expiresAt   time.Time // when the ticket expires
	pinVerified bool      // a valid admin PIN was presented when the ticket was minted
	// totpSecret is the admin TOTP secret in force when the ticket was minted
	// ("" when 2FA was off). The mint request passed the 2FA gate, which is what
	// the browser cannot repeat on an EventSource/WebSocket request (F37000).
	totpSecret string
}

// handleAuthTicket issues a short-lived, single-use ticket that can be passed
// as a query parameter for SSE/WebSocket connections. This avoids putting the
// real token in the URL (which leaks into logs, Referer, browser history).
func (s *Server) handleAuthTicket(w http.ResponseWriter, r *http.Request) {
	// The caller is already authenticated (middleware ran). Extract whichever
	// token they presented: Authorization: Bearer for API keys, or
	// X-Session-Token for browser sessions. Both are accepted by the auth
	// middleware and by redeemTicket, so accepting both here keeps session
	// users from falling back to passing the raw token in the query string —
	// which is exactly the leak the ticket system exists to prevent.
	var realToken string
	if authHeader := r.Header.Get("Authorization"); authHeader != "" {
		if t := strings.TrimPrefix(authHeader, "Bearer "); t != "" && t != authHeader {
			realToken = t
		}
	}
	if realToken == "" {
		realToken = r.Header.Get("X-Session-Token")
	}
	if realToken == "" {
		jsonError(w, "bearer token or session token required", http.StatusBadRequest)
		return
	}

	b := make([]byte, 20)
	if _, err := crand.Read(b); err != nil {
		jsonError(w, "entropy failure", http.StatusInternalServerError)
		return
	}
	ticket := hex.EncodeToString(b)

	const ticketTTL = 30 * time.Second

	s.configMu.RLock()
	totpSecret := s.config.Global.Admin.TOTPSecret
	s.configMu.RUnlock()

	// A PIN that was sent and is wrong (or locked out) is refused here, where
	// the browser can read the answer. Minting a ticket anyway left the
	// terminal to fail at the WebSocket upgrade, which browsers report only as
	// an "abnormal close" (#154). No PIN sent still mints an unverified
	// ticket: SSE and other routes without a PIN use tickets too.
	pinVerified, pinErr := s.pinCheck(r)
	switch pinErr {
	case "invalid_pin":
		jsonError(w, "invalid_pin", http.StatusForbidden)
		return
	case "too_many_attempts":
		jsonError(w, "too many failed attempts; try again later", http.StatusTooManyRequests)
		return
	}

	s.ticketMu.Lock()
	if s.tickets == nil {
		s.tickets = make(map[string]*authTicket)
	}
	// Prune expired tickets.
	now := time.Now()
	for k, t := range s.tickets {
		if now.After(t.expiresAt) {
			delete(s.tickets, k)
		}
	}
	// Bind PIN verification into the ticket: if the (header-authenticated)
	// mint request carried a valid PIN, the redeemed ticket satisfies requirePin
	// so the PIN never has to travel in the WebSocket URL.
	s.tickets[ticket] = &authTicket{
		token:       realToken,
		created:     now,
		expiresAt:   now.Add(ticketTTL),
		pinVerified: pinVerified,
		totpSecret:  totpSecret,
	}
	s.ticketMu.Unlock()

	jsonResponse(w, TicketResponse{Ticket: ticket, ExpiresAt: now.Add(ticketTTL)})
}

// pinCheck reports whether the request carries a valid admin PIN via the
// X-Pin-Code header (or no PIN is configured), used to bind PIN verification
// into a ticket at mint time, and why it failed: "" when the PIN is
// satisfied or simply not sent, "invalid_pin" for a wrong one and
// "too_many_attempts" while the IP is locked out.
func (s *Server) pinCheck(r *http.Request) (bool, string) {
	s.configMu.RLock()
	pin := s.config.Global.Admin.PinCode
	s.configMu.RUnlock()
	if pin == "" {
		return true, ""
	}
	provided := r.Header.Get("X-Pin-Code")
	if provided == "" {
		return false, ""
	}
	// A ticket reports whether it carries the PIN (the gated route it is
	// redeemed on either passes or answers pin_required), so a wrong PIN here is
	// a guess like any other. Counting it keeps the lockout requirePin enforces
	// from being bypassed by guessing through ticket minting (F16100).
	ip := requestIP(r)
	if s.checkRateLimit(ip, "") {
		s.recordAuditR(r, "pin.blocked", r.URL.Path, false)
		return false, "too_many_attempts"
	}
	if subtle.ConstantTimeCompare([]byte(provided), []byte(pin)) == 1 {
		return true, ""
	}
	s.recordAuthFailure(ip, "")
	s.recordAuditR(r, "pin.failed", r.URL.Path, false)
	return false, "invalid_pin"
}

// redeemTicket exchanges a single-use ticket for the real auth token. Returns
// the token ("" if invalid/expired) and whether the ticket was minted with a
// valid admin PIN. Uses atomic delete — single-use: once redeemed, deleted.
func (s *Server) redeemTicket(ticket string) (string, bool) {
	token, pinOK, _ := s.redeemTicketEx(ticket)
	return token, pinOK
}

// redeemTicketEx is redeemTicket plus whether the ticket vouches for the second
// factor: it was minted by a request that passed the 2FA gate, and the admin
// TOTP secret has not changed since (F37000).
func (s *Server) redeemTicketEx(ticket string) (token string, pinOK, totpOK bool) {
	s.configMu.RLock()
	currentSecret := s.config.Global.Admin.TOTPSecret
	s.configMu.RUnlock()

	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	t, ok := s.tickets[ticket]
	if !ok {
		return "", false, false
	}
	if time.Now().After(t.expiresAt) {
		delete(s.tickets, ticket)
		return "", false, false
	}
	// Single-use: delete now so it cannot be redeemed again, then return.
	delete(s.tickets, ticket)
	return t.token, t.pinVerified, currentSecret != "" && t.totpSecret == currentSecret
}

func (s *Server) requireDomainAccess(w http.ResponseWriter, r *http.Request, domain, action string) bool {
	if s.canAccessDomain(r, domain) {
		return true
	}
	if action != "" {
		s.recordAuditR(r, action, "domain: "+domain+" (forbidden)", false)
	}
	jsonError(w, "forbidden: cannot manage this domain", http.StatusForbidden)
	return false
}

func (s *Server) canAccessDomain(r *http.Request, domain string) bool {
	if s.getAuthMgr() == nil {
		return true
	}
	user, ok := auth.UserFromContext(r.Context())
	if !ok || user.Role == auth.RoleAdmin {
		return true
	}
	return s.getAuthMgr().CanManageDomain(user, domain)
}

// isAdmin reports whether the request is from an admin. Single-key mode
// (no auth manager) treats every caller as admin, matching authMiddleware.
func (s *Server) isAdmin(r *http.Request) bool {
	if s.getAuthMgr() == nil {
		return true
	}
	user, ok := auth.UserFromContext(r.Context())
	return ok && user.Role == auth.RoleAdmin
}

// requirePermission enforces the declared role-permission model
// (auth.rolePermissions) for the authenticated user. Admins and single-key mode
// always pass. This wires up the previously-unenforced model so a read-only
// `user` role can no longer perform write actions (VULN-021).
func (s *Server) requirePermission(w http.ResponseWriter, r *http.Request, perm auth.Permission) bool {
	if s.getAuthMgr() == nil {
		return true // single-key mode: the caller is the implicit admin
	}
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	if user.Role == auth.RoleAdmin || s.getAuthMgr().HasPermission(user.Role, perm) {
		return true
	}
	s.recordAuditR(r, "rbac.denied", string(perm), false)
	jsonError(w, "forbidden: your role lacks the "+string(perm)+" permission", http.StatusForbidden)
	return false
}

type adminUserResponse struct {
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	Email     string    `json:"email"`
	Role      auth.Role `json:"role"`
	Domains   []string  `json:"domains,omitempty"`
	APIKey    string    `json:"api_key,omitempty"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	LastLogin time.Time `json:"last_login,omitempty"`
}

func adminUserDTO(user *auth.User, revealAPIKey bool) adminUserResponse {
	apiKey := maskSecret(user.APIKey)
	if revealAPIKey && user.FullAPIKey != "" {
		apiKey = user.FullAPIKey
	} else if revealAPIKey {
		apiKey = user.APIKey
	}
	return adminUserResponse{
		ID:        user.ID,
		Username:  user.Username,
		Email:     user.Email,
		Role:      user.Role,
		Domains:   append([]string(nil), user.Domains...),
		APIKey:    apiKey,
		Enabled:   user.Enabled,
		CreatedAt: user.CreatedAt,
		UpdatedAt: user.UpdatedAt,
		LastLogin: user.LastLogin,
	}
}

// --- SFTP Users ---

// Test seams: account listing and creation use this machine's /etc/passwd,
// useradd and sshd_config.
var (
	siteUserList   = siteuser.ListUsers
	siteUserCreate = siteuser.CreateUserForWebDir
)

func (s *Server) handleUserList(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	users := siteUserList()
	if users == nil {
		users = []siteuser.User{}
	}
	s.nameSiteUserTargets(users)
	limit, offset := parsePagination(r)
	users, total := paginateSlice(users, limit, offset)
	w.Header().Set("Content-Type", "application/json")
	jsonEncode(w, map[string]any{
		"items":  users,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// nameSiteUserTargets corrects the domain of accounts whose name is a hash and
// whose home is not named after the host (an app, a domain with a root of its
// own). The listing can only guess there, and the panel deletes accounts and
// edits keys by that domain: deleting a guessed one answered "deleted" while
// the account kept working (F73250).
func (s *Server) nameSiteUserTargets(users []siteuser.User) {
	var targets map[string]string // account name -> domain or app identity
	for i, u := range users {
		if siteuser.AccountName(u.Domain) == u.Username {
			continue
		}
		if targets == nil {
			targets = map[string]string{}
			s.configMu.RLock()
			for _, d := range s.config.Domains {
				targets[siteuser.AccountName(d.Host)] = d.Host
			}
			s.configMu.RUnlock()
			if s.appsMgr != nil {
				for _, app := range s.appsMgr.Instances() {
					identity := appSFTPIdentity(app.Name)
					targets[siteuser.AccountName(identity)] = identity
				}
			}
		}
		if target, ok := targets[u.Username]; ok {
			users[i].Domain = target
		}
	}
}

// sftpPort is the port to show for a new account: 22 unless sshd is configured
// to listen only elsewhere (F73252).
func sftpPort() string {
	ports := sshSocketPorts()
	if len(ports) == 0 {
		ports = siteuser.SSHPorts(sshdConfigFile)
	}
	if len(ports) == 0 || slices.Contains(ports, 22) {
		return "22"
	}
	return strconv.Itoa(ports[0])
}

func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Domain string `json:"domain"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Domain == "" {
		jsonError(w, "domain is required", http.StatusBadRequest)
		return
	}

	root, err := s.siteUserRoot(req.Domain)
	if err != nil {
		s.logger.Error("siteUserRoot failed", "domain", req.Domain, "error", err)
		jsonError(w, "domain configuration error", http.StatusBadRequest)
		return
	}
	if root == "" {
		jsonError(w, "domain root not found", http.StatusNotFound)
		return
	}

	identity := req.Domain
	if appName, ok := appSFTPTargetName(req.Domain); ok {
		identity = appSFTPIdentity(appName)
	}
	user, password, err := siteUserCreate(root, identity)
	if err != nil {
		s.recordAuditR(r, "user.create", req.Domain, false)
		if errors.Is(err, siteuser.ErrInvalidInput) {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.logger.Error("user creation failed", "domain", req.Domain, "error", err)
		jsonError(w, "user creation failed: "+err.Error(), http.StatusInternalServerError)
		return
	}

	s.recordAuditR(r, "user.create", req.Domain, true)
	s.logger.Info("SFTP user created", "target", req.Domain, "identity", identity, "username", user.Username)
	jsonResponse(w, map[string]string{
		"username":  user.Username,
		"domain":    identity,
		"password":  password,
		"home_dir":  user.HomeDir,
		"web_dir":   user.WebDir,
		"server_ip": serverip.PublicIP(),
		"port":      sftpPort(),
	})
}

func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	identity := domain
	if appName, ok := appSFTPTargetName(domain); ok {
		if !s.requireAdmin(w, r) {
			s.recordAuditR(r, "sftp.delete", "app: "+domain+" (forbidden)", false)
			return
		}
		identity = appSFTPIdentity(appName)
	} else {
		if !s.requireDomainFilesAccess(w, r, domain, "sftp.delete") {
			return
		}
	}
	if !s.requirePin(w, r) {
		return
	}
	if err := siteuser.DeleteUser(identity); err != nil {
		s.recordAuditR(r, "sftp.delete", domain+": "+err.Error(), false)
		jsonError(w, "delete user: "+err.Error(), siteUserErrStatus(err))
		return
	}
	s.recordAuditR(r, "sftp.delete", domain, true)
	s.logger.Info("SFTP user deleted", "target", domain, "identity", identity)
	jsonResponse(w, map[string]string{"status": "deleted", "domain": identity})
}

// testEnsureAuthHook, when set by a test, runs after the config snapshot.
var testEnsureAuthHook func()

func (s *Server) ensureAuthManagerFromConfig() {
	// The snapshot is applied with configMu still read-held. Released first, a
	// slower caller (bootstrap is public) applied its older api_key over a
	// newer rotation: the rotated-out key kept authenticating and the
	// configured one was refused (F66600). configMu before authMu is the order
	// reload's ApplyAuthSettings takes them in.
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	enabled := s.config.Global.Users.Enabled
	webRoot := s.config.Global.WebRoot
	apiKey := s.config.Global.Admin.APIKey
	allowLegacyPlaintext := s.config.Global.Users.AllowLegacyPlaintextAPIKey
	sessionTTL := s.config.Global.Users.SessionTTL
	if testEnsureAuthHook != nil {
		testEnsureAuthHook()
	}

	if !enabled {
		return
	}

	// authMu serializes the lazy init against every authenticated request's
	// read of s.authMgr (authmw closures, require* helpers): bootstrap is
	// public, so two concurrent first-run requests raced the assignment.
	s.authMu.Lock()
	defer s.authMu.Unlock()

	if s.authMgr == nil {
		mgr, err := auth.NewManager(webRoot, apiKey)
		if err != nil {
			if s.logger != nil {
				s.logger.Error("failed to enable multi-user auth from settings", "error", err)
			}
			return
		}
		mgr.SetAllowLegacyPlaintextKey(allowLegacyPlaintext)
		mgr.SetSessionTTL(sessionTTL)
		// As at server start: failed logins go to the audit log (F73155).
		mgr.SetAuditRecorder(s.RecordAuditR)
		s.authMgr = mgr
		if s.logger != nil {
			s.logger.Info("multi-user auth enabled from settings")
		}
		return
	}
	if mgr, ok := s.authMgr.(*auth.Manager); ok {
		mgr.SetAllowLegacyPlaintextKey(allowLegacyPlaintext)
		// A settings PUT of global.admin.api_key / users.session_ttl only
		// changed the config; the live manager captured both at construction
		// and kept honouring the old key until restart (F2170).
		mgr.SetGlobalAPIKey(apiKey)
		mgr.SetSessionTTL(sessionTTL)
	}
}

// ApplyAuthSettings pushes a reloaded config's api_key and users.* switches to
// the live auth manager. The server refreshed only the manager it built at
// startup; one built here lazily (users enabled at runtime) kept a rotated-out
// key valid after a reload (F66400).
func (s *Server) ApplyAuthSettings(apiKey string, allowLegacyPlaintext bool, sessionTTL int) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if mgr, ok := s.authMgr.(*auth.Manager); ok {
		mgr.SetAllowLegacyPlaintextKey(allowLegacyPlaintext)
		mgr.SetGlobalAPIKey(apiKey)
		mgr.SetSessionTTL(sessionTTL)
	}
}

// RenameUserDomain moves the users' assignment of a renamed domain (F73505).
func (d *domainDeps) RenameUserDomain(from, to string) error {
	if mgr, ok := d.s.getAuthMgr().(interface{ RenameDomain(from, to string) error }); ok {
		return mgr.RenameDomain(from, to)
	}
	return nil
}

// ── 2FA / TOTP ──────────────────────────────────────────────────────────────

func (s *Server) handle2FAStatus(w http.ResponseWriter, r *http.Request) {
	s.configMu.RLock()
	enabled := s.config.Global.Admin.TOTPSecret != ""
	s.configMu.RUnlock()
	jsonResponse(w, map[string]bool{"enabled": enabled})
}

func (s *Server) handle2FASetup(w http.ResponseWriter, r *http.Request) {
	// Admin-only: these endpoints mutate the global admin TOTP secret. Without
	// this guard, any authenticated non-admin in multi-user mode could set (and
	// therefore control) the secret, then lock every real admin out via the
	// per-request 2FA gate in authMiddleware.
	if !s.requireAdmin(w, r) {
		return
	}
	s.configMu.RLock()
	existing := s.config.Global.Admin.TOTPSecret
	s.configMu.RUnlock()
	if existing != "" {
		jsonError(w, "2FA is already enabled; disable it first to reconfigure", http.StatusConflict)
		return
	}

	secret, err := GenerateTOTPSecret()
	if err != nil {
		jsonError(w, "failed to generate secret", http.StatusInternalServerError)
		return
	}

	uri := TOTPProvisioningURI(secret, "admin", "UWAS")
	// Don't save yet — user must verify with a valid code first.
	// Store per-user so concurrent 2FA setups don't overwrite each other.
	username := "admin"
	if user, ok := auth.UserFromContext(r.Context()); ok {
		username = user.Username
	}
	s.pendingTOTPMu.Lock()
	if s.pendingTOTP == nil {
		s.pendingTOTP = make(map[string]string)
	}
	s.pendingTOTP[username] = secret
	s.pendingTOTPMu.Unlock()

	jsonResponse(w, map[string]string{
		"secret": secret,
		"uri":    uri,
	})
}

func (s *Server) handle2FAVerify(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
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

	username := "admin"
	if user, ok := auth.UserFromContext(r.Context()); ok {
		username = user.Username
	}

	s.pendingTOTPMu.Lock()
	secret := ""
	if s.pendingTOTP != nil {
		secret = s.pendingTOTP[username]
	}
	s.pendingTOTPMu.Unlock()
	fromPending := secret != ""

	if secret == "" {
		// Already enabled — validate against active secret
		s.configMu.RLock()
		secret = s.config.Global.Admin.TOTPSecret
		s.configMu.RUnlock()
	}

	if secret == "" {
		jsonError(w, "no 2FA setup pending; call /auth/2fa/setup first", http.StatusBadRequest)
		return
	}

	if !s.validateTOTPNoReplay(secret, req.Code) {
		// The /2fa/ routes are exempt from the TOTP gate, so a wrong code
		// here must count toward the same throttle or the 6-digit space can
		// be ground through without limit (F8000).
		s.recordAuthFailure(requestIP(r), "")
		jsonError(w, "invalid code", http.StatusUnauthorized)
		return
	}

	// If this was a pending setup, activate exactly the secret the code was
	// verified against — and only while 2FA is still disabled (F477).
	if fromPending {
		s.pendingTOTPMu.Lock()
		current := s.pendingTOTP[username]
		if current == secret {
			delete(s.pendingTOTP, username)
		}
		s.pendingTOTPMu.Unlock()
		if current != secret {
			jsonError(w, "2FA setup was restarted; verify a code for the new secret", http.StatusConflict)
			return
		}

		s.configMu.Lock()
		if s.config.Global.Admin.TOTPSecret != "" {
			s.configMu.Unlock()
			jsonError(w, "2FA is already enabled; disable it first to reconfigure", http.StatusConflict)
			return
		}
		s.config.Global.Admin.TOTPSecret = secret
		s.configMu.Unlock()
	}

	if err := s.persistConfig(); err != nil && fromPending {
		// Reporting success here would leave 2FA active only until the next
		// restart; roll back and keep the setup pending so it can be retried (F2020).
		s.configMu.Lock()
		s.config.Global.Admin.TOTPSecret = ""
		s.configMu.Unlock()
		s.pendingTOTPMu.Lock()
		if s.pendingTOTP == nil {
			s.pendingTOTP = make(map[string]string)
		}
		s.pendingTOTP[username] = secret
		s.pendingTOTPMu.Unlock()
		jsonError(w, "could not persist 2FA setup: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "2fa.enabled", "TOTP activated", true)

	jsonResponse(w, StatusResponse{Status: "2fa_enabled"})
}

func (s *Server) handle2FADisable(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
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

	s.configMu.RLock()
	secret := s.config.Global.Admin.TOTPSecret
	s.configMu.RUnlock()

	if secret == "" {
		jsonError(w, "2FA is not enabled", http.StatusBadRequest)
		return
	}

	if !s.validateTOTPNoReplay(secret, req.Code) {
		// The /2fa/ routes are exempt from the TOTP gate, so a wrong code
		// here must count toward the same throttle or the 6-digit space can
		// be ground through without limit (F8000).
		s.recordAuthFailure(requestIP(r), "")
		jsonError(w, "invalid code", http.StatusUnauthorized)
		return
	}

	s.configMu.Lock()
	s.config.Global.Admin.TOTPSecret = ""
	s.configMu.Unlock()

	if err := s.persistConfig(); err != nil {
		// 2FA would silently come back after a restart; keep it on and tell
		// the caller the disable did not take effect (F2020).
		s.configMu.Lock()
		s.config.Global.Admin.TOTPSecret = secret
		s.configMu.Unlock()
		jsonError(w, "could not persist 2FA change: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "2fa.disabled", "TOTP deactivated", true)

	jsonResponse(w, StatusResponse{Status: "2fa_disabled"})
}

// minPasswordLength is the minimum length enforced for any password set via the
// admin API (bootstrap, user create, password change/reset). Length is the
// strongest single lever against guessing; 12 matches modern NIST guidance.
const minPasswordLength = 12

// maxPasswordBytes is bcrypt's input limit.
const maxPasswordBytes = 72

// validatePasswordPolicy enforces the password policy at the HTTP boundary. It
// lives at the handler layer (not in auth.Manager) so the Manager stays a pure
// mechanism and policy applies uniformly to externally-supplied passwords.
func validatePasswordPolicy(password string) error {
	if len([]rune(password)) < minPasswordLength {
		return fmt.Errorf("password must be at least %d characters", minPasswordLength)
	}
	// bcrypt refuses longer input. Left to ChangePassword, that came back as a
	// 401, which the dashboard takes for an expired session (F73156).
	if len(password) > maxPasswordBytes {
		return fmt.Errorf("password must be at most %d bytes", maxPasswordBytes)
	}
	return nil
}

func (s *Server) handleUserChangePasswordAuth(w http.ResponseWriter, r *http.Request) {
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	currentUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	username := r.PathValue("username")

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if err := validatePasswordPolicy(req.NewPassword); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Changing your own password always proves the current one, admins
	// included (handleUserUpdateAuth refuses the same shortcut): a hijacked
	// session must not be able to replace the password. Only an admin
	// resetting ANOTHER user's password skips it.
	if currentUser.Role == auth.RoleAdmin && currentUser.Username != username {
		updates := &auth.User{Password: req.NewPassword}
		if err := s.getAuthMgr().UpdateUser(username, updates); err != nil {
			jsonError(w, err.Error(), userMgmtStatus(err))
			return
		}
	} else {
		if currentUser.Username != username {
			jsonError(w, "forbidden", http.StatusForbidden)
			return
		}
		if req.CurrentPassword == "" {
			jsonError(w, "current_password required", http.StatusBadRequest)
			return
		}
		if err := s.getAuthMgr().ChangePassword(username, req.CurrentPassword, req.NewPassword); err != nil {
			// Audited as on the API key route. A change that could not be
			// stored is the server's failure, not a wrong password (F73506).
			status := http.StatusUnauthorized
			if errors.Is(err, auth.ErrNotStored) {
				status = http.StatusInternalServerError
			}
			s.recordAuditR(r, "auth.user.password", username+" ("+err.Error()+")", false)
			jsonError(w, err.Error(), status)
			return
		}
	}

	s.recordAuditR(r, "auth.user.password", username, true)

	jsonResponse(w, map[string]string{"status": "password_changed"})
}

// requirePin checks the X-Pin-Code header against the configured pin_code.
// Returns true if pin is valid or no pin is configured. Returns false and
// sends 403 if pin is required but missing/wrong.
func (s *Server) requirePin(w http.ResponseWriter, r *http.Request) bool {
	s.configMu.RLock()
	pin := s.config.Global.Admin.PinCode
	apiKey := s.config.Global.Admin.APIKey
	multiUser := s.config.Global.Users.Enabled
	s.configMu.RUnlock()

	if pin == "" {
		return true // no pin configured, allow
	}

	// A single-use ticket minted with a valid PIN satisfies the PIN without it
	// ever appearing in the WebSocket URL (VULN-029).
	if v, ok := r.Context().Value(authmw.CtxPinVerified).(bool); ok && v {
		return true
	}

	// Brute-force protection: a short numeric PIN must not be guessable. Block
	// once the per-IP failure threshold is reached, and feed PIN failures into
	// the same limiter (previously they were only audit-logged).
	ip := requestIP(r)
	if s.checkRateLimit(ip, "") {
		s.recordAuditR(r, "pin.blocked", r.URL.Path, false)
		jsonError(w, "too many failed attempts; try again later", http.StatusTooManyRequests)
		return false
	}

	provided := r.Header.Get("X-Pin-Code")
	// The PIN in a `?pin=` query param leaks to history/Referer/logs, so it is
	// accepted ONLY in the no-auth bypass mode (no api_key, no multi-user) where
	// a WebSocket cannot obtain a PIN-bound ticket. Every authenticated
	// deployment must use the X-Pin-Code header or a PIN-bound ticket.
	if provided == "" && apiKey == "" && !multiUser {
		provided = r.URL.Query().Get("pin")
	}
	if provided == "" {
		jsonError(w, "pin_required", http.StatusForbidden)
		return false
	}
	if subtle.ConstantTimeCompare([]byte(provided), []byte(pin)) != 1 {
		s.recordAuthFailure(ip, "")
		s.recordAuditR(r, "pin.failed", r.URL.Path, false)
		jsonError(w, "invalid_pin", http.StatusForbidden)
		return false
	}
	return true
}

// requireAdmin checks if the authenticated user has the admin role.

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	user, ok := auth.UserFromContext(r.Context())
	if !ok || user.Role != auth.RoleAdmin {
		jsonError(w, "admin required", http.StatusForbidden)
		return false
	}
	return true
}

// ── Multi-User Authentication ───────────────────────────────────────────────

// maxLoginUsernameLen is the longest username handleLogin hands to the failure
// limiters; an account's name is at most 32 characters (auth.isValidUsername).
const maxLoginUsernameLen = 64

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	if req.Username == "" || req.Password == "" {
		jsonError(w, "username and password required", http.StatusBadRequest)
		return
	}

	// No account has a name this long (usernames are 3-32 characters), so it
	// is refused before it can become a key of the failure limiter or of the
	// auth manager's lockout table, which would hold request-sized text for
	// the whole window. It still counts against the client's IP.
	if len(req.Username) > maxLoginUsernameLen {
		ip := requestIP(r)
		s.recordAuthFailure(ip, "")
		s.recordAuditR(r, "auth.login.failed", "username too long", false)
		jsonError(w, "invalid credentials", http.StatusUnauthorized)
		return
	}

	session, err := s.authenticateFrom(r, req.Username, req.Password)
	if err != nil {
		ip := requestIP(r)
		s.recordAuthFailure(ip, req.Username)
		if s.webhookMgr != nil {
			s.webhookMgr.Fire(webhook.EventLoginFailed, map[string]any{
				"username": req.Username,
				"ip":       ip,
			})
		}
		if errors.Is(err, auth.ErrTooManyAttempts) { // F73319
			jsonError(w, err.Error(), http.StatusTooManyRequests)
			return
		}
		jsonError(w, "invalid credentials", http.StatusUnauthorized)
		return
	}

	ip := requestIP(r)
	// Login is unauthenticated when invoked, but we know who succeeded — pass
	// the username explicitly rather than relying on context (no middleware ran).
	s.RecordAuditUser("auth.login", req.Username, ip, req.Username, true)
	if s.webhookMgr != nil {
		s.webhookMgr.Fire(webhook.EventLoginSuccess, map[string]any{
			"username": req.Username,
			"ip":       ip,
		})
	}

	jsonResponse(w, LoginResponse{
		Status:    "authenticated",
		Token:     session.Token,
		UserID:    session.UserID,
		Username:  session.Username,
		Role:      string(session.Role),
		Domains:   session.Domains,
		ExpiresAt: session.ExpiresAt,
	})
}

// relayedLoopbackRequest reports whether a request that arrived from the
// loopback peer was not sent by a program on this machine's own browser or CLI:
// a page that rebound a name to 127.0.0.1 presents a Host header it chose, and
// a reverse proxy on this machine forwarding a remote client keeps the public
// Host or adds a forwarding header. The peer address alone cannot tell them
// apart from the operator, which is why the no-credentials mode checks the Host
// as well (F15800, F16101). A peer that is not loopback is not judged here.
func relayedLoopbackRequest(r *http.Request) bool {
	if !authmw.IsLoopbackPeer(r.RemoteAddr) {
		return false
	}
	if !authmw.IsLoopbackHost(r.Host) {
		return true
	}
	for _, h := range []string{"X-Forwarded-For", "X-Real-IP", "Forwarded", "CF-Connecting-IP"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

func (s *Server) handleAuthBootstrap(w http.ResponseWriter, r *http.Request) {
	// Creating the first admin hands out its API key, so the request must be
	// vetted like a no-credentials request before anything is built or read
	// (F44600).
	if relayedLoopbackRequest(r) {
		jsonError(w, "bootstrap answers to this machine's own browser only; open the dashboard on "+
			"127.0.0.1 or set global.admin.api_key", http.StatusForbidden)
		return
	}
	s.ensureAuthManagerFromConfig()
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	s.configMu.RLock()
	apiKey := s.config.Global.Admin.APIKey
	usersEnabled := s.config.Global.Users.Enabled
	s.configMu.RUnlock()
	if !usersEnabled || apiKey != "" {
		jsonError(w, "bootstrap is not available", http.StatusForbidden)
		return
	}
	if len(s.getAuthMgr().ListUsers()) != 0 {
		jsonError(w, "bootstrap is already complete", http.StatusConflict)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Username == "" || req.Password == "" {
		jsonError(w, "username and password required", http.StatusBadRequest)
		return
	}
	if err := validatePasswordPolicy(req.Password); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Atomic create: the "first admin" check and insert happen under one lock
	// inside CreateFirstAdmin, closing the bootstrap TOCTOU.
	user, err := s.getAuthMgr().CreateFirstAdmin(req.Username, req.Email, req.Password)
	if err != nil {
		ip := requestIP(r)
		s.recordAuthFailure(ip, req.Username)
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "already complete") {
			status = http.StatusConflict
		}
		jsonError(w, err.Error(), status)
		return
	}
	session, err := s.getAuthMgr().Authenticate(req.Username, req.Password)
	if err != nil {
		jsonError(w, "bootstrap login failed", http.StatusInternalServerError)
		return
	}

	ip := requestIP(r)
	s.RecordAuditUser("auth.bootstrap", req.Username, ip, req.Username, true)
	jsonResponse(w, LoginResponse{
		Status:    "authenticated",
		Token:     session.Token,
		UserID:    session.UserID,
		Username:  session.Username,
		Role:      string(session.Role),
		Domains:   session.Domains,
		ExpiresAt: session.ExpiresAt,
		APIKey:    user.FullAPIKey,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	// Try to get token from header or body
	token := r.Header.Get("X-Session-Token")
	if token == "" {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
			token = req.Token
		}
	}

	if token != "" {
		s.getAuthMgr().Logout(token)
	}

	s.recordAuditR(r, "auth.logout", "", true)

	jsonResponse(w, map[string]string{"status": "logged_out"})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	jsonResponse(w, adminUserDTO(user, false))
}

func (s *Server) handleUserListAuth(w http.ResponseWriter, r *http.Request) {
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// Only admin can list all users; resellers can only see themselves
	if user.Role != auth.RoleAdmin {
		jsonResponse(w, []adminUserResponse{adminUserDTO(user, false)})
		return
	}

	users := s.getAuthMgr().ListUsers()
	result := make([]adminUserResponse, 0, len(users))
	for _, u := range users {
		result = append(result, adminUserDTO(u, false))
	}

	jsonResponse(w, result)
}

func (s *Server) handleUserGetAuth(w http.ResponseWriter, r *http.Request) {
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	currentUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	username := r.PathValue("username")

	// Users can only get their own info unless they're admin
	if currentUser.Role != auth.RoleAdmin && currentUser.Username != username {
		jsonError(w, "forbidden", http.StatusForbidden)
		return
	}

	user, exists := s.getAuthMgr().GetUser(username)
	if !exists {
		jsonError(w, "invalid credentials", http.StatusNotFound)
		return
	}

	jsonResponse(w, adminUserDTO(user, false))
}

func (s *Server) handleUserCreateAuth(w http.ResponseWriter, r *http.Request) {
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	currentUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Username string   `json:"username"`
		Email    string   `json:"email"`
		Password string   `json:"password"`
		Role     string   `json:"role"`
		Domains  []string `json:"domains"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	// Only admin can create users; resellers can create users only if allowed
	if currentUser.Role != auth.RoleAdmin {
		jsonError(w, "forbidden", http.StatusForbidden)
		return
	}

	role := auth.Role(req.Role)
	if role != auth.RoleAdmin && role != auth.RoleUser && role != auth.RoleReseller {
		jsonError(w, "invalid role", http.StatusBadRequest)
		return
	}
	if err := validatePasswordPolicy(req.Password); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Check if reseller role is allowed
	s.configMu.RLock()
	allowReseller := s.config.Global.Users.AllowReseller
	s.configMu.RUnlock()
	if role == auth.RoleReseller && !allowReseller {
		// Name the switch: the dashboard offers the role regardless (#181).
		jsonError(w, "reseller role not allowed: enable Settings → Multi-User Auth → Allow Resellers (global.users.allow_reseller)", http.StatusBadRequest)
		return
	}

	user, err := s.getAuthMgr().CreateUser(req.Username, req.Email, req.Password, role, req.Domains)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	s.recordAuditR(r, "auth.user.create", req.Username+" ("+req.Role+")", true)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	jsonEncode(w, adminUserDTO(user, true))
}

func (s *Server) handleUserUpdateAuth(w http.ResponseWriter, r *http.Request) {
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	currentUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	username := r.PathValue("username")

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Email    *string  `json:"email,omitempty"`
		Password *string  `json:"password,omitempty"`
		Enabled  *bool    `json:"enabled,omitempty"`
		Domains  []string `json:"domains,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	// Users can only update themselves unless they're admin
	if currentUser.Role != auth.RoleAdmin && currentUser.Username != username {
		jsonError(w, "forbidden", http.StatusForbidden)
		return
	}

	// Self-service password changes must go through the dedicated
	// change-password endpoint, which verifies the current password. Allowing
	// it here would let a hijacked session set a new password without knowing
	// the old one — turning a transient session into persistent account
	// takeover. Admins may still reset OTHER users' passwords.
	if req.Password != nil && currentUser.Username == username {
		jsonError(w, "use the change-password endpoint to change your own password", http.StatusBadRequest)
		return
	}
	if req.Password != nil {
		if err := validatePasswordPolicy(*req.Password); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	updates := &auth.User{}
	if req.Email != nil {
		updates.Email = *req.Email
		updates.EmailSet = true // "" removes the address (F73188)
	}
	if req.Password != nil {
		updates.Password = *req.Password
	}
	if req.Enabled != nil {
		// Disabling the last enabled admin leaves nobody able to sign in or
		// manage users (F10710); refuse it rather than lock the install out.
		if !*req.Enabled && s.isLastEnabledAdmin(username) {
			jsonError(w, "cannot disable the last enabled admin", http.StatusBadRequest)
			return
		}
		updates.Enabled = *req.Enabled
		updates.EnabledSet = true
	}
	if req.Domains != nil {
		// Only admin can change domains
		if currentUser.Role != auth.RoleAdmin {
			jsonError(w, "forbidden: only admin can change domains", http.StatusForbidden)
			return
		}
		updates.Domains = req.Domains
	}

	if err := s.updateUserKeepingAdmin(username, updates); err != nil {
		jsonError(w, err.Error(), userMgmtStatus(err))
		return
	}

	s.recordAuditR(r, "auth.user.update", username, true)

	jsonResponse(w, map[string]string{"status": "updated"})
}

// userMgmtStatus maps a user-manager error onto an HTTP status: a missing user
// is a 404, not a generic 400 (a refused last-admin change stays a 400 like the
// handler pre-check).
func userMgmtStatus(err error) int {
	switch {
	case errors.Is(err, auth.ErrUserNotFound):
		return http.StatusNotFound
	}
	return http.StatusBadRequest
}

// updateUserKeepingAdmin applies updates through the manager's atomic
// last-admin guard when it has one; the handler's isLastEnabledAdmin
// pre-check alone lets two admins disable each other concurrently.
func (s *Server) updateUserKeepingAdmin(username string, updates *auth.User) error {
	mgr := s.getAuthMgr()
	if k, ok := mgr.(interface {
		UpdateUserKeepAdmin(string, *auth.User) error
	}); ok {
		return k.UpdateUserKeepAdmin(username, updates)
	}
	return mgr.UpdateUser(username, updates)
}

// isLastEnabledAdmin reports whether username is an enabled admin and no other
// enabled admin exists.
func (s *Server) isLastEnabledAdmin(username string) bool {
	mgr := s.getAuthMgr()
	if mgr == nil {
		return false
	}
	target, ok := mgr.GetUser(username)
	if !ok || target.Role != auth.RoleAdmin || !target.Enabled {
		return false
	}
	for _, u := range mgr.ListUsers() {
		if u.Username != username && u.Role == auth.RoleAdmin && u.Enabled {
			return false
		}
	}
	return true
}

func (s *Server) handleUserDeleteAuth(w http.ResponseWriter, r *http.Request) {
	if !s.requirePin(w, r) {
		return
	}
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	currentUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	username := r.PathValue("username")

	// Users cannot delete themselves; only admin can delete other users
	if currentUser.Username == username {
		jsonError(w, "cannot delete yourself", http.StatusBadRequest)
		return
	}
	if currentUser.Role != auth.RoleAdmin {
		jsonError(w, "forbidden", http.StatusForbidden)
		return
	}

	var delErr error
	if k, ok := s.getAuthMgr().(interface{ DeleteUserKeepAdmin(string) error }); ok {
		delErr = k.DeleteUserKeepAdmin(username)
	} else {
		delErr = s.getAuthMgr().DeleteUser(username)
	}
	if delErr != nil {
		jsonError(w, delErr.Error(), userMgmtStatus(delErr))
		return
	}

	s.recordAuditR(r, "auth.user.delete", username, true)

	jsonResponse(w, map[string]string{"status": "deleted"})
}

func (s *Server) handleUserRegenerateAPIKeyAuth(w http.ResponseWriter, r *http.Request) {
	if s.getAuthMgr() == nil {
		jsonError(w, "multi-user auth not enabled", http.StatusNotImplemented)
		return
	}

	currentUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		jsonError(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	username := r.PathValue("username")

	// Users can only regenerate their own API key unless they're admin
	if currentUser.Role != auth.RoleAdmin && currentUser.Username != username {
		jsonError(w, "forbidden", http.StatusForbidden)
		return
	}

	// Replacing your own API key mints a credential that outlives every
	// session (a password change drops sessions, not keys), so it proves the
	// current password exactly like changing the password does, admins
	// included. Only an admin replacing ANOTHER user's key skips it.
	if currentUser.Username == username {
		if v, ok := s.getAuthMgr().(interface {
			VerifyPassword(username, password string) error
		}); ok {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			var req struct {
				CurrentPassword string `json:"current_password"`
			}
			// An empty body is a request without a password, not a malformed one.
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				jsonError(w, "invalid JSON", http.StatusBadRequest)
				return
			}
			if req.CurrentPassword == "" {
				jsonError(w, "current_password required", http.StatusBadRequest)
				return
			}
			if err := v.VerifyPassword(username, req.CurrentPassword); err != nil {
				s.recordAuditR(r, "auth.user.apikey", username+" (bad password)", false)
				jsonError(w, err.Error(), http.StatusUnauthorized)
				return
			}
		}
	}

	newKey, err := s.getAuthMgr().RegenerateAPIKey(username)
	if err != nil {
		jsonError(w, err.Error(), userMgmtStatus(err))
		return
	}

	s.recordAuditR(r, "auth.user.apikey", username, true)

	jsonResponse(w, map[string]string{"api_key": newKey})
}

// authenticateFrom logs in through the request-aware entry point when the
// manager has one, so a failed attempt is audited with the client's IP (F1900).
func (s *Server) authenticateFrom(r *http.Request, username, password string) (*auth.Session, error) {
	mgr := s.getAuthMgr()
	if ra, ok := mgr.(interface {
		AuthenticateFromRequest(r *http.Request, username, password, clientIP string) (*auth.Session, error)
	}); ok {
		return ra.AuthenticateFromRequest(r, username, password, requestIP(r))
	}
	return mgr.AuthenticateFrom(username, password, requestIP(r))
}
