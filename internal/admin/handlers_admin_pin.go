package admin

import (
	"encoding/json"
	"net/http"
	"strings"
)

// Admin PIN management (#142). The PIN guards destructive operations, but it
// could only be read or changed by editing pin_code in the config file as root,
// and nothing in the panel said so.

// adminPinStatus is GET /api/v1/auth/pin: whether a PIN is set and where it is
// stored, never the PIN itself.
type adminPinStatus struct {
	Configured bool   `json:"configured"`
	Source     string `json:"source"`
	ConfigPath string `json:"config_path,omitempty"`
}

func (s *Server) handleAdminPinStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	s.configMu.RLock()
	configured := s.config.Global.Admin.PinCode != ""
	s.configMu.RUnlock()
	jsonResponse(w, adminPinStatus{
		Configured: configured,
		Source:     "global.admin.pin_code in the config file",
		ConfigPath: s.configPath,
	})
}

// validAdminPin accepts 4 to 12 digits, the form the PIN prompt expects.
func validAdminPin(pin string) bool {
	if len(pin) < 4 || len(pin) > 12 {
		return false
	}
	for _, c := range pin {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// handleAdminPinChange is POST /api/v1/auth/pin {"new_pin": "..."}. Changing a
// PIN that is set needs the current one (X-Pin-Code, through requirePin and its
// lockout); setting the first one needs only an admin.
func (s *Server) handleAdminPinChange(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if !s.requirePin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	var req struct {
		NewPin string `json:"new_pin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	pin := strings.TrimSpace(req.NewPin)
	if !validAdminPin(pin) {
		jsonError(w, "the PIN must be 4 to 12 digits", http.StatusBadRequest)
		return
	}
	s.configMu.Lock()
	old := s.config.Global.Admin.PinCode
	s.config.Global.Admin.PinCode = pin
	s.configMu.Unlock()
	if err := s.persistConfig(); err != nil {
		s.configMu.Lock()
		s.config.Global.Admin.PinCode = old
		s.configMu.Unlock()
		s.recordAuditR(r, "pin.changed", "admin PIN: "+err.Error(), false)
		jsonError(w, "could not save the PIN: "+err.Error(), http.StatusInternalServerError)
		return
	}
	detail := "admin PIN changed"
	if old == "" {
		detail = "admin PIN set"
	}
	s.recordAuditR(r, "pin.changed", detail, true)
	jsonResponse(w, StatusResponse{Status: "pin_changed"})
}
