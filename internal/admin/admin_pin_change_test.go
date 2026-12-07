package admin

import (
	"net/http"
	"strings"
	"testing"
)

// #142: the admin PIN can be seen as configured and changed from the panel;
// changing a set PIN needs the current one.
func TestAdminPinChange(t *testing.T) {
	const key, pin = "api-key-pin", "135791"
	h := pinChain(t, key, pin)
	hdr := func(p string) map[string]string {
		m := map[string]string{"Authorization": "Bearer " + key, "X-Requested-With": "XMLHttpRequest", "Content-Type": "application/json"}
		if p != "" {
			m["X-Pin-Code"] = p
		}
		return m
	}
	post := func(body, p string) (int, string) {
		r := strings.NewReader(body)
		return pinDoBody(h, "POST", "/api/v1/auth/pin", r, hdr(p))
	}

	if code, body := pinDo(h, "GET", "/api/v1/auth/pin", hdr("")); code != 200 || !strings.Contains(body, `"configured":true`) || strings.Contains(body, pin) {
		t.Fatalf("status = %d %s", code, body)
	}
	if code, body := post(`{"new_pin":"246802"}`, ""); code != http.StatusForbidden || !strings.Contains(body, "pin_required") {
		t.Fatalf("change without the current PIN = %d %s", code, body)
	}
	if code, body := post(`{"new_pin":"12ab"}`, pin); code != http.StatusBadRequest {
		t.Fatalf("non-numeric PIN = %d %s", code, body)
	}
	if code, body := post(`{"new_pin":"246802"}`, pin); code != 200 {
		t.Fatalf("change = %d %s", code, body)
	}
	// The new PIN is now the one the gate checks.
	if code, body := pinDo(h, "POST", "/api/v1/auth/ticket", hdr(pin)); code != http.StatusForbidden {
		t.Fatalf("old PIN still accepted: %d %s", code, body)
	}
	if code, body := pinDo(h, "POST", "/api/v1/auth/ticket", hdr("246802")); code != 200 {
		t.Fatalf("new PIN refused: %d %s", code, body)
	}
}
