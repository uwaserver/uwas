package admin

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
)

// F73452: php.max_response bounds server memory, so only an admin may set it,
// and a domain update keeps it.
func TestMaxResponseIsAdminOnly(t *testing.T) {
	e := newHostConflictEnv(t, []config.Domain{{Host: "reseller.com", Type: "php", PHP: config.PHPConfig{MaxResponse: 1 << 20}}})
	stored := func() config.ByteSize {
		e.s.configMu.RLock()
		defer e.s.configMu.RUnlock()
		return e.s.config.Domains[0].PHP.MaxResponse
	}
	if code := e.do(http.MethodPut, "/api/v1/domains/reseller.com", `{"php":{"max_response":1099511627776,"max_upload":1048576}}`, auth.RoleReseller, "reseller.com"); code != 200 || stored() != 1<<20 {
		t.Errorf("update: %d, stored %d", code, stored())
	}
	if code := e.do(http.MethodPost, "/api/v1/domains", `{"host":"a.reseller.com","type":"php","ssl":{"mode":"off"},"php":{"max_response":1099511627776}}`,
		auth.RoleReseller, "reseller.com", "a.reseller.com"); code != http.StatusForbidden {
		t.Errorf("add: %d, want 403", code)
	}
	raw := func(limit string) int {
		b, _ := json.Marshal(map[string]string{"content": "host: reseller.com\ntype: php\nroot: " + e.s.config.Domains[0].Root + "\nssl:\n  mode: \"off\"\nphp:\n  max_response: " + limit + "\n"})
		return e.do(http.MethodPut, "/api/v1/config/domains/reseller.com/raw", string(b), auth.RoleReseller, "reseller.com")
	}
	if code := raw("100GB"); code != http.StatusForbidden {
		t.Errorf("raw: %d, want 403", code)
	}
	if code := raw("1MB"); code == http.StatusForbidden {
		t.Errorf("raw with the stored value: %d", code)
	}
}
