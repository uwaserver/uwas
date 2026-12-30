package admin

import (
	"net/http"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
)

// F73849: "client_ca": "" was answered 200 and the stored CA kept, so the
// domains API could switch client certificates on but not off again.
func TestDomainUpdateClearsClientCertificates(t *testing.T) {
	put := func(body string, role auth.Role, want int) config.SSLConfig {
		t.Helper()
		d := config.Domain{Host: "a.com", Type: "static"}
		d.SSL.ClientCA, d.SSL.ClientAuth, d.SSL.MinVersion = "/etc/uwas/ca.pem", "require", "1.3"
		e := newHostConflictEnv(t, []config.Domain{d})
		if code := e.do(http.MethodPut, "/api/v1/domains/a.com", body, role, "a.com"); code != want {
			t.Errorf("%s as %s: status %d, want %d", body, role, code, want)
		}
		e.s.configMu.RLock()
		defer e.s.configMu.RUnlock()
		return e.s.config.Domains[0].SSL
	}
	kept := config.SSLConfig{Mode: "off", ClientCA: "/etc/uwas/ca.pem", ClientAuth: "require", MinVersion: "1.3"}
	// Control: what is not sent stays.
	if got := put(`{"ssl":{"mode":"off"}}`, auth.RoleAdmin, http.StatusOK); got != kept {
		t.Fatalf("control: %+v", got)
	}
	want := config.SSLConfig{Mode: "off", MinVersion: "1.3"}
	for _, body := range []string{`{"ssl":{"client_ca":"","client_auth":""}}`, `{"SSL":{"Client_CA":"","Client_Auth":""}}`} {
		if got := put(body, auth.RoleAdmin, http.StatusOK); got != want {
			t.Errorf("%s answered 200 and stored %+v", body, got)
		}
	}
	// "require" without a CA would let everybody in.
	if got := put(`{"ssl":{"client_ca":""}}`, auth.RoleAdmin, http.StatusBadRequest); got != kept {
		t.Errorf("a refused update changed the domain: %+v", got)
	}
	// Resellers may not change the CA, so not remove it either.
	if got := put(`{"ssl":{"client_ca":"","client_auth":""}}`, auth.RoleReseller, http.StatusForbidden); got != kept {
		t.Errorf("a reseller removed the client CA: %+v", got)
	}
}
