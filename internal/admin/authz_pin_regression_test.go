package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/bandwidth"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/cronjob"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/metrics"
)

func newPinAuthTestServer(t *testing.T, pin string) *Server {
	t.Helper()
	cfg := &config.Config{
		Global: config.GlobalConfig{
			Admin: config.AdminConfig{
				Listen:  "127.0.0.1:0",
				PinCode: pin,
			},
		},
		Domains: []config.Domain{
			{Host: "example.com", Root: t.TempDir()},
		},
	}
	s := New(cfg, logger.New("error", "text"), metrics.New())
	s.configPath = filepath.Join(t.TempDir(), "uwas.yaml")
	return s
}

func withAdminCtx(r *http.Request) *http.Request {
	return r.WithContext(auth.WithUser(r.Context(), &auth.User{
		ID:       "admin-1",
		Username: "admin",
		Role:     auth.RoleAdmin,
		Enabled:  true,
	}))
}

func withRoleUserCtx(r *http.Request, domains ...string) *http.Request {
	return r.WithContext(auth.WithUser(r.Context(), &auth.User{
		ID:       "user-1",
		Username: "viewer",
		Role:     auth.RoleUser,
		Domains:  domains,
		Enabled:  true,
	}))
}

// F72754: handleCronExecute must enforce requirePin when PinCode is configured.
func TestCronExecuteRequiresPin(t *testing.T) {
	s := newPinAuthTestServer(t, "1234")
	s.SetCronMonitor(cronjob.NewMonitor(""))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/cron/execute",
		bytes.NewBufferString(`{"domain":"example.com","command":"echo hi"}`))
	req = withAdminCtx(req)
	rec := httptest.NewRecorder()
	s.handleCronExecute(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("handleCronExecute without PIN status = %d (%s), want 403", rec.Code, rec.Body.String())
	}
}

// F72755: handleSSHKeyAdd and handleSSHKeyDelete must require PermDomainUpdate,
// and handleSSHKeyAdd must enforce requirePin.
func TestSSHKeyAddAndDeleteRequireDomainUpdateAndPin(t *testing.T) {
	s := newPinAuthTestServer(t, "1234")
	mgr, err := auth.NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	s.SetAuthManager(mgr)

	// Read-only RoleUser assigned to example.com must be rejected on Add and Delete.
	addReq := httptest.NewRequest(http.MethodPost, "/api/v1/users/example.com/ssh-keys",
		bytes.NewBufferString(`{"public_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockKey test@example"}`))
	addReq.SetPathValue("domain", "example.com")
	addReq = withRoleUserCtx(addReq, "example.com")
	addRec := httptest.NewRecorder()
	s.handleSSHKeyAdd(addRec, addReq)
	if addRec.Code != http.StatusForbidden {
		t.Fatalf("RoleUser handleSSHKeyAdd status = %d (%s), want 403", addRec.Code, addRec.Body.String())
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/users/example.com/ssh-keys",
		bytes.NewBufferString(`{"fingerprint":"SHA256:abc"}`))
	delReq.SetPathValue("domain", "example.com")
	delReq = withRoleUserCtx(delReq, "example.com")
	delRec := httptest.NewRecorder()
	s.handleSSHKeyDelete(delRec, delReq)
	if delRec.Code != http.StatusForbidden {
		t.Fatalf("RoleUser handleSSHKeyDelete status = %d (%s), want 403", delRec.Code, delRec.Body.String())
	}

	// Admin without X-Pin-Code must be rejected on handleSSHKeyAdd.
	adminAddReq := httptest.NewRequest(http.MethodPost, "/api/v1/users/example.com/ssh-keys",
		bytes.NewBufferString(`{"public_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockKey test@example"}`))
	adminAddReq.SetPathValue("domain", "example.com")
	adminAddReq = withAdminCtx(adminAddReq)
	adminAddRec := httptest.NewRecorder()
	s.handleSSHKeyAdd(adminAddRec, adminAddReq)
	if adminAddRec.Code != http.StatusForbidden {
		t.Fatalf("Admin handleSSHKeyAdd without PIN status = %d (%s), want 403", adminAddRec.Code, adminAddRec.Body.String())
	}
}

// F72756: handleBandwidthReset must require PermDomainUpdate so RoleUser cannot reset counters.
func TestBandwidthResetRequiresDomainUpdate(t *testing.T) {
	s := newPinAuthTestServer(t, "")
	mgr, err := auth.NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	s.SetAuthManager(mgr)
	s.SetBandwidthManager(bandwidth.NewManager(nil))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/bandwidth/example.com/reset", nil)
	req.SetPathValue("host", "example.com")
	req = withRoleUserCtx(req, "example.com")
	rec := httptest.NewRecorder()
	s.handleBandwidthReset(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("RoleUser handleBandwidthReset status = %d (%s), want 403", rec.Code, rec.Body.String())
	}
}

// F72757: handleSoftwareDelete must enforce requirePin when PinCode is configured.
func TestSoftwareDeleteRequiresPin(t *testing.T) {
	s := newPinAuthTestServer(t, "1234")

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/software/nonexistent?volumes=true", nil)
	req.SetPathValue("name", "nonexistent")
	req = withAdminCtx(req)
	rec := httptest.NewRecorder()
	s.handleSoftwareDelete(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("handleSoftwareDelete without PIN status = %d (%s), want 403", rec.Code, rec.Body.String())
	}
}
