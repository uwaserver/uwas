// Package cloudflare provides admin API handlers for Cloudflare integration
// (account connection, tunnel management, zone import, cache purge).
// Extracted from the admin package following the same pattern as
// internal/admin/database (refactor.md A17).
package cloudflare

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	cfintegration "github.com/uwaserver/uwas/internal/cloudflare"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/domainutil"
	"github.com/uwaserver/uwas/internal/respond"
)

var MkdirAllFn = os.MkdirAll // test hook

// InstallCloudflaredFn runs the package manager; tests must replace it.
var InstallCloudflaredFn = cfintegration.InstallCloudflared

// Deps is the interface the sub-package needs from the admin Server.
type Deps interface {
	// Auth
	RequireAdmin(w http.ResponseWriter, r *http.Request) bool
	// CF API operations (tests mock cfHTTPClient in admin package)
	ValidateToken(token, accountID string) (string, error)
	FetchZones(token string) ([]Zone, error)
	FetchDNSRecords(token, zoneID string) ([]DNSRecord, error)
	PurgeCache(token, url string, everything bool) error
	NormalizeCIDRs(ranges []string) ([]string, error)
	// Logging
	LogInfo(msg string, args ...any)
	LogWarn(msg string, args ...any)
	LogError(msg string, args ...any)
	// Audit
	RecordAudit(r *http.Request, action, detail string, success bool)
	// Config access
	CloudflareIPRanges() ([]string, string) // returns (ranges, lastSynced)
	SetCloudflareIPRanges(ranges []string, lastSynced string)
	PersistConfig() error
	NotifyDomainChange()
	// Cloudflare state management
	LoadCloudflareState() *State
	SaveCloudflareState(st *State) error
	// Tunnel CRUD via CF API
	CreateTunnelAPI(token, accountID, name, hostname, localTarget string) (tunnel Tunnel, err error)
	DeleteTunnelAPI(token, accountID, tunnelID string) error
	TunnelStatusOf(id string) (running bool, pid int, uptime string)
	TunnelStart(id, token string) error
	TunnelStop(id string) error
	TunnelForget(id string)
	TunnelTail(id string) string
	// Config mutation for zone import
	AddDomain(d config.Domain)
	ExistingDomains() map[string]bool
	WebRoot() string
	// IP sync (delegates to cloudflare integration package)
	FetchIPRanges(r *http.Request) ([]string, error)
}

// State mirrors the admin package's cloudflareState (kept here to avoid
// importing admin). The admin adapter translates between the two.
type State struct {
	SchemaVersion int       `json:"schema_version,omitempty"`
	Token         string    `json:"token"`
	AccountID     string    `json:"account_id"`
	Email         string    `json:"email"`
	Tunnels       []Tunnel  `json:"tunnels"`
	Connected     bool      `json:"connected"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Tunnel mirrors the admin package's cloudflareTunnel.
type Tunnel struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Hostname       string    `json:"hostname"`
	LocalTarget    string    `json:"local_target"`
	ConnectorToken string    `json:"connector_token"`
	ZoneID         string    `json:"zone_id"`
	DNSRecordID    string    `json:"dns_record_id"`
	CreatedAt      time.Time `json:"created_at,omitempty"`
	Domain         string    `json:"domain,omitempty"`
	// Stored as "off" so that tunnels saved by older versions start with UWAS.
	AutoStartOff bool `json:"auto_start_off,omitempty"`
	Stopped      bool `json:"stopped,omitempty"` // by hand, or never started yet
}

// StartsWithUWAS reports whether the tunnel is started when UWAS starts.
func (t Tunnel) StartsWithUWAS() bool {
	return !t.AutoStartOff && !t.Stopped && t.ConnectorToken != ""
}

// setStopped remembers whether a tunnel was stopped by hand, which outlasts a
// restart (F73166). The caller holds stateMu.
func (h *Handler) setStopped(st *State, id string, stopped bool) {
	for i := range st.Tunnels {
		if st.Tunnels[i].ID == id && st.Tunnels[i].Stopped != stopped {
			st.Tunnels[i].Stopped = stopped
			if err := h.deps.SaveCloudflareState(st); err != nil {
				h.deps.LogError("cloudflare state save failed", "error", err.Error())
			}
		}
	}
}

// TunnelView is the sanitized tunnel response.
type TunnelView struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Hostname    string    `json:"hostname"`
	LocalTarget string    `json:"local_target"`
	CreatedAt   time.Time `json:"created_at,omitempty"`
	Running     bool      `json:"running"`
	PID         int       `json:"pid,omitempty"`
	Uptime      string    `json:"uptime,omitempty"`
	AutoStart   bool      `json:"auto_start"`
}

// Zone represents a Cloudflare zone.
type Zone struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Plan   string `json:"plan,omitempty"`
}

// DNSRecord represents a Cloudflare DNS record.
type DNSRecord struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Content  string `json:"content"`
	TTL      int    `json:"ttl"`
	Proxied  bool   `json:"proxied"`
	Priority int    `json:"priority"`
}

// cfHTTPClient bounds outbound Cloudflare API calls.
var cfHTTPClient = &http.Client{Timeout: 30 * time.Second}

// Handler holds Cloudflare admin API handlers.
type Handler struct {
	deps Deps
	// stateMu serializes the load→modify→save sequences of the handlers that
	// rewrite Cloudflare state. LoadCloudflareState returns a copy and
	// SaveCloudflareState replaces the stored state wholesale, so two
	// overlapping sequences would otherwise drop each other's changes (F436).
	stateMu sync.Mutex
}

// New creates a Cloudflare Handler.
func New(deps Deps) *Handler {
	return &Handler{deps: deps}
}

// ── Helpers ──

// jsonEncode writes v as JSON to w, logging on write failure so truncated
// responses never silently corrupt client state.
func jsonEncode(w http.ResponseWriter, v any) {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "[WARN] admin/cloudflare: JSON write failed: %v\n", err)
	}
}
func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	jsonEncode(w, data)
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	respond.Error(w, code, msg)
}

// maskToken returns the last 4 chars of the token prefixed with stars.
func maskToken(token string) string {
	if len(token) <= 4 {
		return "****"
	}
	return "****" + token[len(token)-4:]
}

func tunnelToView(t Tunnel, deps Deps) TunnelView {
	view := TunnelView{
		ID:          t.ID,
		Name:        t.Name,
		Hostname:    t.Hostname,
		LocalTarget: t.LocalTarget,
		CreatedAt:   t.CreatedAt,
		AutoStart:   !t.AutoStartOff,
	}
	running, pid, uptime := deps.TunnelStatusOf(t.ID)
	view.Running = running
	view.PID = pid
	view.Uptime = uptime
	return view
}

// stopTunnels stops and forgets the runner processes of tunnels that are being
// dropped from state, so none is left running with no record to stop it by.
func (h *Handler) stopTunnels(tunnels []Tunnel) {
	for _, t := range tunnels {
		_ = h.deps.TunnelStop(t.ID) // not running is fine
		h.deps.TunnelForget(t.ID)
	}
}

// saveState persists st. On failure it logs, records a failed audit entry and
// answers 500, so the client is never told a change was saved when it was not.
func (h *Handler) saveState(w http.ResponseWriter, r *http.Request, st *State, action, detail string) bool {
	if err := h.deps.SaveCloudflareState(st); err != nil {
		h.deps.LogError("cloudflare state save failed", "error", err)
		h.deps.RecordAudit(r, action, detail, false)
		jsonError(w, "cloudflare state could not be saved: "+err.Error(), http.StatusInternalServerError)
		return false
	}
	return true
}

// domainAdder is implemented by adapters that can check for an existing host
// and append under one lock, so overlapping imports cannot add a host twice.
type domainAdder interface {
	AddDomainIfAbsent(d config.Domain) bool
}

// ── Handlers ──

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	// The panel offers tunnels only when cloudflared_installed is true (F73160).
	info := cfintegration.DetectCloudflared()
	resp := map[string]any{
		"connected":             false,
		"cloudflared_installed": info.Installed,
		"cloudflared_version":   info.Version,
	}
	if st := h.deps.LoadCloudflareState(); st != nil {
		resp["connected"] = st.Connected
		resp["email"] = st.Email
		resp["account_id"] = st.AccountID
		resp["token_mask"] = maskToken(st.Token)
		resp["updated_at"] = st.UpdatedAt
		resp["tunnel_count"] = len(st.Tunnels)
	}
	jsonResponse(w, resp)
}

func (h *Handler) IPs(w http.ResponseWriter, r *http.Request) {
	ranges, lastSynced := h.deps.CloudflareIPRanges()
	jsonResponse(w, map[string]any{
		"ip_ranges":   ranges,
		"last_synced": lastSynced,
		"count":       len(ranges),
	})
}

func (h *Handler) IPsUpdate(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		IPRanges []string `json:"ip_ranges"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.deps.RecordAudit(r, "cloudflare.ips.update", "invalid JSON body", false)
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	ranges, err := h.deps.NormalizeCIDRs(req.IPRanges)
	if err != nil {
		h.deps.RecordAudit(r, "cloudflare.ips.update", err.Error(), false)
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.deps.SetCloudflareIPRanges(ranges, "")
	if err := h.deps.PersistConfig(); err != nil {
		h.deps.RecordAudit(r, "cloudflare.ips.update", err.Error(), false)
		jsonError(w, "failed to persist config: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "cloudflare.ips.update", fmt.Sprintf("ranges: %d", len(ranges)), true)
	jsonResponse(w, map[string]any{
		"status": "updated", "ip_ranges": ranges, "count": len(ranges),
	})
}

func (h *Handler) IPsSync(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	// Fetch from Cloudflare API — delegate to adapter
	ranges, err := h.deps.FetchIPRanges(r)
	if err != nil {
		h.deps.RecordAudit(r, "cloudflare.ips.sync", err.Error(), false)
		jsonError(w, "sync failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	h.deps.SetCloudflareIPRanges(ranges, now)
	if err := h.deps.PersistConfig(); err != nil {
		h.deps.RecordAudit(r, "cloudflare.ips.sync", err.Error(), false)
		jsonError(w, "failed to persist config: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "cloudflare.ips.sync", fmt.Sprintf("ranges: %d", len(ranges)), true)
	jsonResponse(w, map[string]any{
		"status": "synced", "ip_ranges": ranges, "last_synced": now, "count": len(ranges),
	})
}

func (h *Handler) Connect(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Token     string `json:"token"`
		AccountID string `json:"account_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Token == "" || req.AccountID == "" {
		jsonError(w, "token and account_id are required", http.StatusBadRequest)
		return
	}
	email, err := h.deps.ValidateToken(req.Token, req.AccountID)
	if err != nil {
		jsonError(w, "invalid token: "+err.Error(), http.StatusBadRequest)
		return
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	st := h.deps.LoadCloudflareState()
	if st == nil {
		st = &State{}
	}
	h.stopTunnels(st.Tunnels)
	st.Token = req.Token
	st.AccountID = req.AccountID
	st.Email = email
	st.Tunnels = []Tunnel{}
	st.Connected = true
	st.UpdatedAt = time.Now()
	if !h.saveState(w, r, st, "cloudflare.connect", "account: "+req.AccountID) {
		return
	}
	h.deps.RecordAudit(r, "cloudflare.connect", "account: "+req.AccountID, true)
	jsonResponse(w, map[string]string{"status": "connected"})
}

func (h *Handler) Disconnect(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	st := h.deps.LoadCloudflareState()
	oldAccountID := ""
	if st != nil {
		h.stopTunnels(st.Tunnels)
		oldAccountID = st.AccountID
		st.Connected = false
		st.Token = ""
		st.AccountID = ""
		st.Email = ""
		st.Tunnels = nil
	}
	if !h.saveState(w, r, st, "cloudflare.disconnect", "account: "+oldAccountID) {
		return
	}
	if oldAccountID != "" {
		h.deps.RecordAudit(r, "cloudflare.disconnect", "account: "+oldAccountID, true)
	}
	jsonResponse(w, map[string]string{"status": "disconnected"})
}

func (h *Handler) CachePurge(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	st := h.deps.LoadCloudflareState()
	if st == nil || !st.Connected {
		jsonError(w, "not connected to Cloudflare", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		URL        string `json:"url"`
		Everything bool   `json:"everything"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	// Neither field set purges nothing; answering "purged" for it would be a lie.
	if req.URL == "" && !req.Everything {
		jsonError(w, "url or everything is required", http.StatusBadRequest)
		return
	}
	detail := "url: " + req.URL + ", everything: " + fmt.Sprintf("%v", req.Everything)
	if err := h.deps.PurgeCache(st.Token, req.URL, req.Everything); err != nil {
		h.deps.RecordAudit(r, "cloudflare.cache.purge", detail, false)
		code := http.StatusInternalServerError
		if errors.Is(err, errNoZoneForURL) {
			code = http.StatusBadRequest
		}
		jsonError(w, err.Error(), code)
		return
	}
	h.deps.RecordAudit(r, "cloudflare.cache.purge", detail, true)
	jsonResponse(w, map[string]string{"status": "purged"})
}

func (h *Handler) Tunnels(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	st := h.deps.LoadCloudflareState()
	if st == nil || !st.Connected {
		jsonResponse(w, []TunnelView{})
		return
	}
	views := make([]TunnelView, 0, len(st.Tunnels))
	for _, t := range st.Tunnels {
		views = append(views, tunnelToView(t, h.deps))
	}
	jsonResponse(w, views)
}

func (h *Handler) TunnelCreate(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	// Held across the CF API call so the duplicate checks and the append below
	// apply to the state that is finally saved.
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	st := h.deps.LoadCloudflareState()
	if st == nil || !st.Connected {
		jsonError(w, "not connected to Cloudflare", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Name        string `json:"name"`
		Hostname    string `json:"hostname"`
		LocalTarget string `json:"local_target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Hostname = strings.TrimSpace(strings.ToLower(req.Hostname))
	req.LocalTarget = strings.TrimSpace(req.LocalTarget)
	if req.Name == "" || req.Hostname == "" {
		jsonError(w, "name and hostname are required", http.StatusBadRequest)
		return
	}
	if !isValidHostname(req.Hostname) {
		jsonError(w, "invalid hostname", http.StatusBadRequest)
		return
	}
	if err := validateLocalTarget(req.LocalTarget); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	for _, t := range st.Tunnels {
		if strings.EqualFold(t.Name, req.Name) {
			jsonError(w, "a tunnel named "+req.Name+" already exists", http.StatusConflict)
			return
		}
		if strings.EqualFold(t.Hostname, req.Hostname) {
			jsonError(w, "hostname "+req.Hostname+" is already attached to a tunnel", http.StatusConflict)
			return
		}
	}
	// Create tunnel via CF API (adapter handles the actual API calls).
	tunnel, err := h.deps.CreateTunnelAPI(st.Token, st.AccountID, req.Name, req.Hostname, req.LocalTarget)
	if err != nil {
		h.deps.RecordAudit(r, "cloudflare.tunnel.create", req.Name+" → "+req.Hostname, false)
		jsonError(w, err.Error(), http.StatusBadGateway)
		return
	}
	tunnel.CreatedAt = time.Now()
	tunnel.Stopped = true // until the first Start
	st.Tunnels = append(st.Tunnels, tunnel)
	st.UpdatedAt = time.Now()
	if !h.saveState(w, r, st, "cloudflare.tunnel.create", req.Name+" → "+req.Hostname) {
		return
	}
	h.deps.RecordAudit(r, "cloudflare.tunnel.create", req.Name+" → "+req.Hostname, true)
	jsonResponse(w, tunnelToView(tunnel, h.deps))
}

func (h *Handler) TunnelDelete(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		jsonError(w, "tunnel id required", http.StatusBadRequest)
		return
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	st := h.deps.LoadCloudflareState()
	if st == nil {
		jsonError(w, "not connected to Cloudflare", http.StatusBadRequest)
		return
	}
	found := false
	var newTunnels []Tunnel
	for _, t := range st.Tunnels {
		if t.ID == id {
			found = true
		} else {
			newTunnels = append(newTunnels, t)
		}
	}
	if !found {
		jsonError(w, "tunnel not found", http.StatusNotFound)
		return
	}
	// Delete via CF API
	if err := h.deps.DeleteTunnelAPI(st.Token, st.AccountID, id); err != nil {
		h.deps.LogWarn("CF tunnel delete failed", "id", id, "error", err)
		h.deps.RecordAudit(r, "cloudflare.tunnel.delete", "id: "+id, false)
		jsonError(w, "failed to delete tunnel from Cloudflare: "+err.Error(), http.StatusBadGateway)
		return
	}
	st.Tunnels = newTunnels
	st.UpdatedAt = time.Now()
	h.deps.TunnelStop(id)
	h.deps.TunnelForget(id)
	if !h.saveState(w, r, st, "cloudflare.tunnel.delete", "id: "+id) {
		return
	}
	h.deps.RecordAudit(r, "cloudflare.tunnel.delete", "id: "+id, true)
	jsonResponse(w, map[string]string{"status": "deleted"})
}

func (h *Handler) TunnelStart(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		jsonError(w, "tunnel id required", http.StatusBadRequest)
		return
	}
	// Held until the connector is spawned: a TunnelDelete, Disconnect or Connect
	// landing between the lookup and the spawn dropped the tunnel and stopped
	// nothing, and the connector started afterwards kept running with no record
	// left to stop it by (TunnelStop answered 404) (F69000).
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	st := h.deps.LoadCloudflareState()
	// Check tunnel existence first (404) before connected state.
	var found bool
	var connectorToken string
	if st != nil {
		for _, t := range st.Tunnels {
			if t.ID == id {
				found = true
				connectorToken = t.ConnectorToken
				break
			}
		}
	}
	if !found {
		jsonError(w, "tunnel not found", http.StatusNotFound)
		return
	}
	token := connectorToken
	if token == "" {
		jsonError(w, "no connector token for tunnel", http.StatusBadRequest)
		return
	}
	if err := h.deps.TunnelStart(id, token); err != nil {
		h.deps.RecordAudit(r, "cloudflare.tunnel.start", "id: "+id, false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.setStopped(st, id, false)
	h.deps.RecordAudit(r, "cloudflare.tunnel.start", "id: "+id, true)
	jsonResponse(w, map[string]string{"status": "started"})
}

func (h *Handler) TunnelStop(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		jsonError(w, "tunnel id required", http.StatusBadRequest)
		return
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	st := h.deps.LoadCloudflareState()
	// Check tunnel existence first (404).
	found := false
	if st != nil {
		for _, t := range st.Tunnels {
			if t.ID == id {
				found = true
				break
			}
		}
	}
	if !found {
		jsonError(w, "tunnel not found", http.StatusNotFound)
		return
	}
	h.setStopped(st, id, true)
	if err := h.deps.TunnelStop(id); err != nil {
		h.deps.RecordAudit(r, "cloudflare.tunnel.stop", "id: "+id, false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "cloudflare.tunnel.stop", "id: "+id, true)
	jsonResponse(w, map[string]string{"status": "stopped"})
}

// TunnelUpdate changes whether a tunnel starts with UWAS. A running tunnel keeps
// running.
func (h *Handler) TunnelUpdate(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req struct {
		AutoStart *bool `json:"auto_start"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.AutoStart == nil {
		jsonError(w, "auto_start is required", http.StatusBadRequest)
		return
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	st := h.deps.LoadCloudflareState()
	if st != nil {
		for i := range st.Tunnels {
			t := &st.Tunnels[i]
			if t.ID != id {
				continue
			}
			t.AutoStartOff = !*req.AutoStart
			detail := fmt.Sprintf("id: %s auto_start: %v", id, *req.AutoStart)
			if !h.saveState(w, r, st, "cloudflare.tunnel.update", detail) {
				return
			}
			h.deps.RecordAudit(r, "cloudflare.tunnel.update", detail, true)
			jsonResponse(w, tunnelToView(*t, h.deps))
			return
		}
	}
	jsonError(w, "tunnel not found", http.StatusNotFound)
}

func (h *Handler) TunnelLogs(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		jsonError(w, "tunnel id required", http.StatusBadRequest)
		return
	}
	st := h.deps.LoadCloudflareState()
	found := false
	if st != nil {
		for _, t := range st.Tunnels {
			if t.ID == id {
				found = true
				break
			}
		}
	}
	if !found {
		jsonError(w, "tunnel not found", http.StatusNotFound)
		return
	}
	jsonResponse(w, map[string]string{"logs": h.deps.TunnelTail(id)})
}

func (h *Handler) CloudflaredInstall(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	info, err := InstallCloudflaredFn()
	if err != nil {
		h.deps.RecordAudit(r, "cloudflare.cloudflared.install", "failed: "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "cloudflare.cloudflared.install", "version: "+info.Version, true)
	jsonResponse(w, info)
}

func (h *Handler) Zones(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	st := h.deps.LoadCloudflareState()
	if st == nil || !st.Connected {
		jsonResponse(w, []any{})
		return
	}
	zones, err := h.deps.FetchZones(st.Token)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, zones)
}

func (h *Handler) ZoneImport(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	zoneID := r.PathValue("id")
	if zoneID == "" {
		jsonError(w, "zone id required", http.StatusBadRequest)
		return
	}
	st := h.deps.LoadCloudflareState()
	if st == nil || !st.Connected {
		jsonError(w, "not connected to Cloudflare", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		DefaultType string   `json:"default_type"`
		DefaultRoot string   `json:"default_root"`
		DryRun      bool     `json:"dry_run"`
		Hostnames   []string `json:"hostnames"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.DefaultType == "" {
		req.DefaultType = "static"
	}
	switch req.DefaultType {
	case "static", "php":
	case "proxy", "redirect":
		// The import has no upstream or redirect target to give them, and a
		// config holding such a domain does not load at the next start (F72779).
		jsonError(w, "cannot import as "+req.DefaultType+": a "+req.DefaultType+" domain needs its own backend or target; import as static or php and edit the domain, or add it on the Domains page", http.StatusBadRequest)
		return
	default:
		jsonError(w, "default_type must be one of: static, php", http.StatusBadRequest)
		return
	}
	records, err := h.deps.FetchDNSRecords(st.Token, zoneID)
	if err != nil {
		jsonError(w, "fetch records failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var whitelist map[string]bool
	if len(req.Hostnames) > 0 {
		whitelist = make(map[string]bool, len(req.Hostnames))
		for _, h := range req.Hostnames {
			whitelist[strings.ToLower(strings.TrimSuffix(h, "."))] = true
		}
	}
	// Keyed like config validation, the domain API and the migration import: an
	// apex and its www twin (or an IDN and its punycode form) are one site.
	seen := map[string]int{}
	var hostnames []string
	for _, rec := range records {
		switch rec.Type {
		case "A", "AAAA", "CNAME":
		default:
			continue
		}
		host := strings.TrimSuffix(strings.ToLower(rec.Name), ".")
		if host == "" {
			continue
		}
		if strings.HasSuffix(host, ".cfargotunnel.com") {
			continue
		}
		// Service names such as _acme-challenge.* or s1._domainkey.* are DNS
		// plumbing, not sites; they are not valid hostnames for a domain.
		if !config.IsValidHostname(host) {
			continue
		}
		if whitelist != nil && !whitelist[host] {
			continue
		}
		key := importHostKey(host)
		if i, dup := seen[key]; dup {
			// Prefer the apex: the domain itself serves its www twin.
			if strings.HasPrefix(hostnames[i], "www.") && !strings.HasPrefix(host, "www.") {
				hostnames[i] = host
			}
			continue
		}
		seen[key] = len(hostnames)
		hostnames = append(hostnames, host)
	}
	existing := map[string]bool{}
	for host := range h.deps.ExistingDomains() {
		existing[importHostKey(host)] = true
	}
	webRoot := h.deps.WebRoot()
	if webRoot == "" {
		webRoot = "/var/www"
	}
	added := []string{}
	skipped := []string{}
	for _, host := range hostnames {
		if existing[importHostKey(host)] {
			skipped = append(skipped, host)
			continue
		}
		if req.DryRun {
			added = append(added, host)
			continue
		}
		root := req.DefaultRoot
		if root == "" {
			root = filepath.Join(webRoot, host, "public_html")
		} else {
			root = strings.ReplaceAll(root, "{host}", host)
		}
		d := config.Domain{
			Host: host,
			Type: req.DefaultType,
			Root: root,
			SSL:  config.SSLConfig{Mode: "auto"},
		}
		if d.Type == "php" {
			d.PHP.IndexFiles = []string{"index.php", "index.html"}
			d.Htaccess = config.HtaccessConfig{Mode: "import"}
			d.Security.WAF.Enabled = true
			d.Security.BlockedPaths = []string{".git", ".env", "wp-config.php"}
		}
		d.Cache.Enabled = true
		d.Cache.TTL = 3600
		if root != "" {
			if err := MkdirAllFn(root, 0755); err != nil {
				skipped = append(skipped, host)
				continue
			}
		}
		if a, ok := h.deps.(domainAdder); ok {
			// The snapshot above can be stale: another import may have added
			// this host since. Re-check and append under the config lock.
			if !a.AddDomainIfAbsent(d) {
				skipped = append(skipped, host)
				continue
			}
		} else {
			h.deps.AddDomain(d)
		}
		existing[importHostKey(host)] = true
		added = append(added, host)
	}
	var perr error
	if len(added) > 0 && !req.DryRun {
		if n, ok := h.deps.(interface{ NotifyDomainChangeErr() error }); ok {
			perr = n.NotifyDomainChangeErr()
		} else {
			h.deps.NotifyDomainChange()
		}
	}
	detail := fmt.Sprintf("zone: %s, added: %d, skipped: %d", zoneID, len(added), len(skipped))
	if perr != nil {
		h.deps.RecordAudit(r, "cloudflare.zones.import", detail+": "+perr.Error(), false)
		jsonError(w, "domains imported but could not be persisted: "+perr.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "cloudflare.zones.import", detail, true)
	if req.DryRun {
		jsonResponse(w, map[string]any{
			"added": added, "skipped": skipped, "total": len(hostnames), "dry_run": true,
		})
		return
	}
	jsonResponse(w, map[string]any{
		"added": added, "skipped": skipped, "total": len(hostnames),
	})
}

// ── CF API helpers (self-contained, no admin dependency) ──

// cfErrors is the error list of a Cloudflare API answer.
type cfErrors struct {
	Errors []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

// reason is the first error as ": [code] message", or "" without one.
func (e cfErrors) reason() string {
	if len(e.Errors) == 0 {
		return ""
	}
	return fmt.Sprintf(": [%d] %s", e.Errors[0].Code, e.Errors[0].Message)
}

func ValidateToken(token, accountID string) (string, error) {
	return ValidateTokenWithClient(cfHTTPClient, token, accountID)
}

func ValidateTokenWithClient(client *http.Client, token, accountID string) (string, error) {
	req, err := http.NewRequest("GET", "https://api.cloudflare.com/client/v4/user/tokens/verify", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var result struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&result); err != nil {
		return "", fmt.Errorf("token verify: malformed response: %w", err)
	}
	if !result.Success {
		if len(result.Errors) > 0 {
			return "", fmt.Errorf("[%d] %s", result.Errors[0].Code, result.Errors[0].Message)
		}
		return "", fmt.Errorf("token validation failed")
	}
	req2, err := http.NewRequest("GET", "https://api.cloudflare.com/client/v4/accounts/"+accountID, nil)
	if err != nil {
		return "", fmt.Errorf("account request: %w", err)
	}
	req2.Header.Set("Authorization", "Bearer "+token)
	resp2, err := client.Do(req2)
	if err != nil {
		return "", err
	}
	defer resp2.Body.Close()
	var acc struct {
		cfErrors
		Success bool `json:"success"`
		Result  struct {
			Name string `json:"name"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp2.Body, 8<<20)).Decode(&acc); err != nil {
		return "", fmt.Errorf("account fetch: malformed response: %w", err)
	}
	if !acc.Success {
		return "", fmt.Errorf("account validation failed%s", acc.reason())
	}
	return acc.Result.Name, nil
}

func FetchZones(token string) ([]Zone, error) {
	return FetchZonesWithClient(cfHTTPClient, token)
}

func FetchZonesWithClient(client *http.Client, token string) ([]Zone, error) {
	const perPage = 50
	const maxPages = 50
	all := make([]Zone, 0, perPage)
	for page := 1; page <= maxPages; page++ {
		url := fmt.Sprintf("https://api.cloudflare.com/client/v4/zones?per_page=%d&page=%d", perPage, page)
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		var result struct {
			Success bool `json:"success"`
			Result  []struct {
				ID     string `json:"id"`
				Name   string `json:"name"`
				Status string `json:"status"`
				Plan   struct {
					Name string `json:"name"`
				} `json:"plan"`
			} `json:"result"`
			ResultInfo struct {
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
			Errors []struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"errors"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&result)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if err != nil {
			// Closed above first: returning before the close leaked the
			// connection on every malformed page, e.g. an edge HTML 502 (F69001).
			return nil, fmt.Errorf("zones page %d: malformed response: %w", page, err)
		}
		if !result.Success {
			if len(result.Errors) > 0 {
				return nil, fmt.Errorf("[%d] %s", result.Errors[0].Code, result.Errors[0].Message)
			}
			return nil, fmt.Errorf("failed to fetch zones (page %d)", page)
		}
		for _, z := range result.Result {
			all = append(all, Zone{ID: z.ID, Name: z.Name, Status: z.Status, Plan: z.Plan.Name})
		}
		if result.ResultInfo.TotalPages == 0 || page >= result.ResultInfo.TotalPages {
			break
		}
		if len(result.Result) < perPage {
			break
		}
	}
	return all, nil
}

func FetchDNSRecords(token, zoneID string) ([]DNSRecord, error) {
	return FetchDNSRecordsWithClient(cfHTTPClient, token, zoneID)
}

func FetchDNSRecordsWithClient(client *http.Client, token, zoneID string) ([]DNSRecord, error) {
	// Cloudflare returns 100 records per page by default; read every page so
	// zone import does not silently skip the rest (F437).
	const perPage = 100
	const maxPages = 100
	var records []DNSRecord
	for page := 1; ; page++ {
		if page > maxPages {
			return nil, fmt.Errorf("DNS records fetch: more than %d pages", maxPages)
		}
		url := fmt.Sprintf("https://api.cloudflare.com/client/v4/zones/%s/dns_records?per_page=%d&page=%d", zoneID, perPage, page)
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			// zoneID comes from the admin route's {id} path value; a control
			// character in it fails URL parsing. Return the error instead of
			// panicking on the nil req below.
			return nil, fmt.Errorf("DNS records fetch: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		var result struct {
			Success bool `json:"success"`
			Result  []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Name     string `json:"name"`
				Content  string `json:"content"`
				TTL      int    `json:"ttl"`
				Proxied  bool   `json:"proxied"`
				Priority int    `json:"priority"`
			} `json:"result"`
			ResultInfo struct {
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
			cfErrors
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&result)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("DNS records fetch: malformed response: %w", err)
		}
		if !result.Success {
			return nil, fmt.Errorf("failed to fetch DNS records%s", result.reason())
		}
		for _, r := range result.Result {
			records = append(records, DNSRecord{ID: r.ID, Type: r.Type, Name: r.Name, Content: r.Content, TTL: r.TTL, Proxied: r.Proxied, Priority: r.Priority})
		}
		if result.ResultInfo.TotalPages == 0 || page >= result.ResultInfo.TotalPages || len(result.Result) < perPage {
			break
		}
	}
	if records == nil {
		records = []DNSRecord{}
	}
	return records, nil
}

// errNoZoneForURL answers a URL purge whose host is in none of the zones.
var errNoZoneForURL = errors.New("no Cloudflare zone of this account covers the url")

// zoneForURL returns the zone rawURL belongs to: the longest zone name its host
// equals or is under. A name may be listed twice (a zone moved to another
// account); the active one wins.
func zoneForURL(zones []Zone, rawURL string) (Zone, error) {
	u, err := neturl.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return Zone{}, fmt.Errorf("%w: a full URL such as https://example.com/style.css is needed", errNoZoneForURL)
	}
	host := config.CanonicalHost(u.Hostname())
	var best Zone
	bestName := ""
	for _, z := range zones {
		name := config.CanonicalHost(z.Name)
		if name == "" || (host != name && !strings.HasSuffix(host, "."+name)) {
			continue
		}
		if len(name) > len(bestName) || (name == bestName && best.Status != "active" && z.Status == "active") {
			best, bestName = z, name
		}
	}
	if bestName == "" {
		return Zone{}, fmt.Errorf("%w: %s", errNoZoneForURL, host)
	}
	return best, nil
}

// PurgeCache purges cache for a URL in its zone, or everything across all zones.
func PurgeCache(token, url string, everything bool) error {
	return PurgeCacheWithClient(cfHTTPClient, token, url, everything)
}

func PurgeCacheWithClient(client *http.Client, token, url string, everything bool) error {
	if url == "" && !everything {
		return fmt.Errorf("cache purge needs a url or everything")
	}
	zones, err := FetchZonesWithClient(client, token)
	if err != nil {
		return err
	}
	if !everything {
		// Another zone refuses the URL, which ended the purge before the URL's
		// own zone was reached (F73016).
		zone, err := zoneForURL(zones, url)
		if err != nil {
			return err
		}
		zones = []Zone{zone}
	}
	// A zone that refuses (not active yet, or outside the token's scope) must
	// not keep the others from being purged (F73378).
	var failed []error
	for _, zone := range zones {
		var payload []byte
		if everything {
			payload = []byte(`{"purge_everything":true}`)
		} else {
			payload, _ = json.Marshal(map[string][]string{"files": {url}})
		}
		req, err := http.NewRequest("POST", "https://api.cloudflare.com/client/v4/zones/"+zone.ID+"/purge_cache", bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("cache purge failed for zone %s: %w", zone.ID, err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		var answer cfErrors
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			failed = append(failed, fmt.Errorf("cache purge failed for zone %s: HTTP %d%s", zone.Name, resp.StatusCode, answer.reason()))
		}
	}
	return errors.Join(failed...)
}

// importHostKey is the form under which two spellings of one site compare
// equal (case, trailing dot, www prefix, punycode).
func importHostKey(host string) string {
	return config.CanonicalHost(domainutil.CanonicalDomainHostname(host))
}

// isValidHostname checks if a hostname is valid.
func isValidHostname(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, c := range label {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

// validateLocalTarget enforces a small whitelist of cloudflared service URLs.
func validateLocalTarget(target string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return fmt.Errorf("local_target is required (e.g. http://localhost:8080)")
	}
	if strings.HasPrefix(target, "http_status:") {
		return nil
	}
	for _, scheme := range []string{"http://", "https://", "tcp://", "ssh://", "rdp://", "unix:"} {
		if strings.HasPrefix(target, scheme) {
			return nil
		}
	}
	return fmt.Errorf("local_target must start with one of: http://, https://, tcp://, ssh://, rdp://, unix:, http_status")
}
