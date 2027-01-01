package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/firewall"
	"github.com/uwaserver/uwas/internal/siteuser"
)

// Test seams for firewall ops that shell out to ufw (TestMain points these at
// safe no-ops so `go test` never runs real ufw commands).
var (
	firewallGetStatus  = firewall.GetStatus
	firewallAllowPort  = firewall.AllowPortFromComment
	firewallDenyPort   = firewall.DenyPortFromComment
	firewallDeleteRule = firewall.DeleteRule
	firewallMoveRule   = firewall.MoveRule
	firewallDisable    = firewall.Disable

	firewallEnableWithRollback = firewall.EnableWithRollback
	firewallConfirmEnable      = firewall.ConfirmEnable

	// Reached only when a delete/move request names the rule it expects;
	// tests that send one put a fake ufw first on PATH.
	firewallDeleteRuleExpecting = firewall.DeleteRuleExpecting
	firewallDeleteRuleWithIPv6  = firewall.DeleteRuleWithIPv6
	firewallMoveRuleExpecting   = firewall.MoveRuleExpecting
)

// firewallRollbackWindow is how long after enabling ufw the panel has to
// confirm access before the firewall auto-disables. Long enough to click the
// button, short enough that a locked-out operator is not stranded.
const firewallRollbackWindow = 60 * time.Second

// sshdConfigFile is read to learn where sshd listens; tests point it elsewhere.
var sshdConfigFile = "/etc/ssh/sshd_config"

// sshSocketPorts tells where systemd listens on sshd's behalf (F73593).
var sshSocketPorts = siteuser.SSHSocketPorts

// extraSSHPorts returns the ports besides 22 on which sshd is configured to
// listen. Enabling the firewall opened 22 only: with sshd on another port no
// new SSH session got in, and the rollback did not help, because the panel's
// confirmation works without SSH (F73006). A port that a rule already names is
// left to that rule, so a source restriction chosen by the operator is not
// widened.
func extraSSHPorts(rules []firewall.Rule) []string {
	var ports []string
	listening := append(siteuser.SSHPorts(sshdConfigFile), sshSocketPorts()...)
	slices.Sort(listening)
	for _, p := range slices.Compact(listening) {
		if p != 22 && !slices.ContainsFunc(rules, func(r firewall.Rule) bool { return ruleNamesPort(r, p) }) {
			ports = append(ports, strconv.Itoa(p))
		}
	}
	return ports
}

// ruleNamesPort reports whether r's port, comma list or lo:hi range holds port.
func ruleNamesPort(r firewall.Rule, port int) bool {
	spec, _, _ := strings.Cut(r.Port, "/")
	for _, part := range strings.Split(spec, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), ":")
		if !isRange {
			hi = lo
		}
		from, err1 := strconv.Atoi(lo)
		to, err2 := strconv.Atoi(hi)
		if err1 == nil && err2 == nil && from <= port && port <= to {
			return true
		}
	}
	return false
}

// uwasFirewallPorts returns the ports UWAS needs open when enabling the
// firewall. Entries are "port" (tcp) or "port/proto". SSH (22) and the web
// ports are always included — losing SSH is why people fear `ufw enable`.
// UDP/443 is included for HTTP/3 (QUIC). Localhost-only listeners are skipped.
func uwasFirewallPorts(g config.GlobalConfig) []string {
	seen := map[string]bool{}
	var ports []string
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		ports = append(ports, p)
	}
	add("22")
	add("80")
	add("443")
	add("443/udp") // HTTP/3 (QUIC)
	for _, listen := range []string{g.HTTPListen, g.HTTPSListen, g.Admin.Listen, g.SFTPListen, g.MCP.Listen} {
		if listen == "" {
			continue
		}
		host, port, err := net.SplitHostPort(listen)
		if err != nil || port == "" {
			continue
		}
		if host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost") {
			continue
		}
		add(port)
	}
	// QUIC shares the HTTPS listen port when it is not the default 443.
	if g.HTTPSListen != "" {
		host, port, err := net.SplitHostPort(g.HTTPSListen)
		if err == nil && port != "" && port != "443" {
			if host != "127.0.0.1" && host != "::1" && !strings.EqualFold(host, "localhost") {
				add(port + "/udp")
			}
		}
	}
	return ports
}

// ============ Firewall ============

func (s *Server) handleFirewallStatus(w http.ResponseWriter, r *http.Request) {
	// Admin only, like every other firewall route: the rule list is host-wide
	// and the heal below runs ufw as root.
	if !s.requireAdmin(w, r) {
		return
	}
	// Heal IPv4 default deny if an older move left only the v6 twin.
	_ = firewall.HealDefaultDeny()
	st := firewallGetStatus()
	s.configMu.RLock()
	missing := missingWebPorts(st, s.config.Global)
	s.configMu.RUnlock()
	jsonResponse(w, struct {
		firewall.Status
		// MissingWebPorts are UWAS's public HTTP/HTTPS ports ("443/tcp")
		// that an active firewall has no allow rule for: with a DROP input
		// policy the sites are unreachable on them (#174).
		MissingWebPorts []string `json:"missing_web_ports,omitempty"`
	}{st, missing})
}

// missingWebPorts lists the HTTP and HTTPS listen ports (tcp) that an active
// firewall does not allow from everywhere. Loopback-only listeners are skipped.
func missingWebPorts(st firewall.Status, g config.GlobalConfig) []string {
	if !st.Active {
		return nil
	}
	var missing []string
	seen := map[int]bool{}
	for _, listen := range []string{g.HTTPListen, g.HTTPSListen} {
		host, portStr, err := net.SplitHostPort(listen)
		if err != nil {
			continue
		}
		if host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost") {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || seen[port] {
			continue
		}
		seen[port] = true
		if !firewall.AllowsPort(st.Rules, port, "tcp") {
			missing = append(missing, portStr+"/tcp")
		}
	}
	return missing
}

// firewallRuleDetail renders a port/proto/source rule for the audit log.
func firewallRuleDetail(port, proto, from string) string {
	d := "port: " + port
	if proto != "" {
		d += "/" + proto
	}
	if from != "" {
		d += " from: " + from
	}
	return d
}

// siteUserErrStatus answers 400 for a request the caller itself got wrong (a
// malformed key, an empty key identifier) and 500 for a failure of the host.
func siteUserErrStatus(err error) int {
	if errors.Is(err, siteuser.ErrInvalidInput) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// firewallErrStatus answers 400 for a rule the request itself got wrong and 500
// for a failure of the firewall backend.
func firewallErrStatus(err error) int {
	if errors.Is(err, firewall.ErrInvalidRule) {
		return http.StatusBadRequest
	}
	if errors.Is(err, firewall.ErrRuleChanged) {
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// firewallCommentDetail adds a rule's comment to its audit entry.
func firewallCommentDetail(comment string) string {
	if c := strings.TrimSpace(comment); c != "" {
		return " (comment: " + c + ")"
	}
	return ""
}

func (s *Server) handleFirewallAllow(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Port    string `json:"port"`
		Proto   string `json:"proto"`
		From    string `json:"from"`
		Comment string `json:"comment"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Empty port = any port; empty from = anywhere — but not both (that would
	// be a blanket allow any/any which must never come from the panel form).
	if strings.TrimSpace(req.Port) == "" && strings.TrimSpace(req.From) == "" {
		jsonError(w, "port or source IP required", http.StatusBadRequest)
		return
	}
	rule := firewallRuleDetail(req.Port, req.Proto, req.From) + firewallCommentDetail(req.Comment)
	if err := firewallAllowPort(req.Port, req.Proto, req.From, req.Comment); err != nil {
		s.recordAuditR(r, "firewall.allow", rule+": "+err.Error(), false)
		jsonError(w, err.Error(), firewallErrStatus(err))
		return
	}
	s.recordAuditR(r, "firewall.allow", rule, true)
	s.logger.Info("firewall allow", "port", req.Port, "proto", req.Proto, "from", req.From)
	jsonResponse(w, map[string]string{"status": "allowed", "port": req.Port})
}

func (s *Server) handleFirewallDeny(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Port    string `json:"port"`
		Proto   string `json:"proto"`
		From    string `json:"from"`
		Comment string `json:"comment"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Port) == "" && strings.TrimSpace(req.From) == "" {
		jsonError(w, "port or source IP required", http.StatusBadRequest)
		return
	}
	rule := firewallRuleDetail(req.Port, req.Proto, req.From) + firewallCommentDetail(req.Comment)
	if err := firewallDenyPort(req.Port, req.Proto, req.From, req.Comment); err != nil {
		s.recordAuditR(r, "firewall.deny", rule+": "+err.Error(), false)
		jsonError(w, err.Error(), firewallErrStatus(err))
		return
	}
	s.recordAuditR(r, "firewall.deny", rule, true)
	s.logger.Info("firewall deny", "port", req.Port, "proto", req.Proto, "from", req.From)
	jsonResponse(w, map[string]string{"status": "denied", "port": req.Port})
}

func (s *Server) handleFirewallMove(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	numStr := r.PathValue("number")
	// Atoi, not Sscanf: "3abc" or "1e2" must not name rule 3 or rule 1.
	num, err := strconv.Atoi(numStr)
	if err != nil || num <= 0 {
		jsonError(w, "invalid rule number", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Direction string `json:"direction"`
		// Expect is the rule as GET /api/v1/firewall listed it at number.
		// Numbers are positions that shift on every insert (the autoblocker
		// inserts at 1), so the move is refused with 409 unless the rule
		// there is still this one (F68501). Omitted, the number alone counts.
		Expect *firewall.Rule `json:"expect"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	move := func() error { return firewallMoveRule(num, req.Direction) }
	if req.Expect != nil {
		move = func() error { return firewallMoveRuleExpecting(num, req.Direction, *req.Expect) }
	}
	if err := move(); err != nil {
		s.recordAuditR(r, "firewall.move", "rule "+numStr+" "+req.Direction+": "+err.Error(), false)
		jsonError(w, err.Error(), firewallErrStatus(err))
		return
	}
	s.recordAuditR(r, "firewall.move", "rule "+numStr+" "+req.Direction, true)
	jsonResponse(w, map[string]string{"status": "moved", "direction": req.Direction})
}

func (s *Server) handleFirewallDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !s.requirePin(w, r) {
		return
	}
	numStr := r.PathValue("number")
	num, err := strconv.Atoi(numStr)
	if err != nil {
		jsonError(w, "invalid rule number", http.StatusBadRequest)
		return
	}
	if num < 0 {
		jsonError(w, "invalid rule number", http.StatusBadRequest)
		return
	}
	// An optional body {"expect": <rule as listed>} makes the delete refuse
	// with 409 when another rule holds that number by now: positions shift on
	// every insert, and the autoblocker inserts at 1 — a stale number deleted
	// whatever rule had moved there, the SSH allow among them (F68500).
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Expect *firewall.Rule `json:"expect"`
		// WithIPv6 also deletes the same rule for IPv6; it needs expect.
		WithIPv6 bool `json:"with_ipv6"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Rules listed while the firewall is off have no number; only "expect" says
	// which one is meant (F73218).
	if num == 0 && req.Expect == nil {
		jsonError(w, "invalid rule number", http.StatusBadRequest)
		return
	}
	del := func() error { return firewallDeleteRule(num) }
	if req.Expect != nil {
		del = func() error { return firewallDeleteRuleExpecting(num, *req.Expect) }
		if req.WithIPv6 && num > 0 {
			del = func() error { return firewallDeleteRuleWithIPv6(num, *req.Expect) }
		}
	}
	if err := del(); err != nil {
		s.recordAuditR(r, "firewall.delete", "rule "+numStr+": "+err.Error(), false)
		jsonError(w, err.Error(), firewallErrStatus(err))
		return
	}
	s.recordAuditR(r, "firewall.delete", "rule "+numStr, true)
	jsonResponse(w, map[string]string{"status": "deleted"})
}

func (s *Server) handleFirewallEnable(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	s.configMu.RLock()
	ports := uwasFirewallPorts(s.config.Global)
	s.configMu.RUnlock()
	for _, p := range extraSSHPorts(firewallGetStatus().Rules) {
		if !slices.Contains(ports, p) {
			ports = append(ports, p)
		}
	}

	// Allow UWAS's own ports first, then enable with an automatic rollback: if
	// the enable drops the operator's connection they cannot confirm, and the
	// firewall reverts on its own before they are locked out for good.
	if err := firewallEnableWithRollback(firewallRollbackWindow, ports); err != nil {
		s.recordAuditR(r, "firewall.enable", err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "firewall.enable", "ports: "+strings.Join(ports, ","), true)
	s.logger.Info("firewall enabled with rollback", "allowed_ports", ports,
		"rollback_seconds", int(firewallRollbackWindow.Seconds()))
	jsonResponse(w, map[string]any{
		"status":           "enabled",
		"rollback_seconds": int(firewallRollbackWindow.Seconds()),
		"allowed_ports":    ports,
	})
}

// handleFirewallConfirm cancels the pending auto-rollback: the operator has
// confirmed they still have access, so the firewall stays on.
func (s *Server) handleFirewallConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	confirmed := firewallConfirmEnable()
	s.recordAuditR(r, "firewall.confirm", "was_pending: "+strconv.FormatBool(confirmed), true)
	s.logger.Info("firewall enable confirmed", "was_pending", confirmed)
	jsonResponse(w, map[string]any{"status": "confirmed", "was_pending": confirmed})
}

func (s *Server) handleFirewallDisable(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !s.requirePin(w, r) {
		return
	}
	if err := firewallDisable(); err != nil {
		s.recordAuditR(r, "firewall.disable", err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "firewall.disable", "ufw disabled", true)
	jsonResponse(w, map[string]string{"status": "disabled"})
}

// ============ SSH Keys ============

func (s *Server) handleSSHKeyList(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	identity := domain
	if appName, ok := appSFTPTargetName(domain); ok {
		if !s.requireAdmin(w, r) {
			s.recordAuditR(r, "ssh.keys.list", "app: "+domain+" (forbidden)", false)
			return
		}
		identity = appSFTPIdentity(appName)
	} else {
		if !s.requireDomainFilesAccess(w, r, domain, "ssh.keys.list") {
			return
		}
	}
	root, err := s.siteUserRoot(domain)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if root == "" {
		jsonError(w, "domain root not found", http.StatusNotFound)
		return
	}

	keys := siteuser.ListSSHKeysForWebDir(root, identity)
	if keys == nil {
		keys = []string{}
	}
	jsonResponse(w, keys)
}

func (s *Server) handleSSHKeyAdd(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	identity := domain
	if appName, ok := appSFTPTargetName(domain); ok {
		if !s.requireAdmin(w, r) {
			s.recordAuditR(r, "ssh.keys.add", "app: "+domain+" (forbidden)", false)
			return
		}
		identity = appSFTPIdentity(appName)
	} else {
		if !s.requirePermission(w, r, auth.PermDomainUpdate) {
			return
		}
		if !s.requireDomainFilesAccess(w, r, domain, "ssh.keys.add") {
			return
		}
	}
	if !s.requirePin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		PublicKey string `json:"public_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Cheap shape check only; siteuser parses and canonicalizes the key. OpenSSH
	// key types also include ecdsa-sha2-* and sk-* (FIDO), not just ssh-*.
	if k := strings.TrimSpace(req.PublicKey); !strings.HasPrefix(k, "ssh-") &&
		!strings.HasPrefix(k, "ecdsa-sha2-") && !strings.HasPrefix(k, "sk-") {
		jsonError(w, "invalid SSH public key (must start with ssh-, ecdsa-sha2- or sk-)", http.StatusBadRequest)
		return
	}

	root, err := s.siteUserRoot(domain)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if root == "" {
		jsonError(w, "domain root not found", http.StatusNotFound)
		return
	}

	if err := siteuser.AddSSHKeyForWebDir(root, identity, req.PublicKey); err != nil {
		s.recordAuditR(r, "ssh.keys.add", domain+": "+err.Error(), false)
		jsonError(w, err.Error(), siteUserErrStatus(err))
		return
	}
	s.recordAuditR(r, "ssh.keys.add", domain, true)
	s.logger.Info("SSH key added", "target", domain, "identity", identity)
	jsonResponse(w, map[string]string{"status": "added"})
}

func (s *Server) handleSSHKeyDelete(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	identity := domain
	if appName, ok := appSFTPTargetName(domain); ok {
		if !s.requireAdmin(w, r) {
			s.recordAuditR(r, "ssh.keys.delete", "app: "+domain+" (forbidden)", false)
			return
		}
		identity = appSFTPIdentity(appName)
	} else {
		if !s.requirePermission(w, r, auth.PermDomainUpdate) {
			return
		}
		if !s.requireDomainFilesAccess(w, r, domain, "ssh.keys.delete") {
			return
		}
	}
	if !s.requirePin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	root, err := s.siteUserRoot(domain)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if root == "" {
		jsonError(w, "domain root not found", http.StatusNotFound)
		return
	}

	if err := siteuser.RemoveSSHKeyForWebDir(root, identity, req.Fingerprint); err != nil {
		s.recordAuditR(r, "ssh.keys.delete", domain+": "+err.Error(), false)
		jsonError(w, err.Error(), siteUserErrStatus(err))
		return
	}
	s.recordAuditR(r, "ssh.keys.delete", domain, true)
	jsonResponse(w, map[string]string{"status": "removed"})
}
