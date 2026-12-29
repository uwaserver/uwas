package admin

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// F73802: the SMTP login can be saved in the panel, and the password leaves the
// server only masked.
func TestSettingsCarryEmailLogin(t *testing.T) {
	const secret = "canary-mail-password"
	s := settingsTestServer(t)
	putSettings(t, s, `{"global.alerting.email_user":"alerts@example.com","global.alerting.email_password":"`+secret+`"}`)
	a := func() [2]string {
		return [2]string{s.config.Global.Alerting.EmailUser, s.config.Global.Alerting.EmailPassword}
	}
	want := [2]string{"alerts@example.com", secret}
	if a() != want {
		t.Fatalf("saved %q", a())
	}
	body := settingsBody(t, s)
	masked, _ := body["global.alerting.email_password"].(string)
	if body["global.alerting.email_user"] != "alerts@example.com" || !strings.HasPrefix(masked, "****") || masked == secret {
		t.Errorf("settings show %v / %q", body["global.alerting.email_user"], masked)
	}
	// Saving the form again sends the masked value back.
	putSettings(t, s, `{"global.alerting.email_password":"`+masked+`"}`)
	if a() != want {
		t.Errorf("after saving the masked value: %q", a())
	}
	for _, path := range []string{"/api/v1/settings/notifications", "/api/v1/config/raw", "/api/v1/config/export", "/api/v1/settings"} {
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || strings.Contains(rec.Body.String(), secret) {
			t.Errorf("GET %s: %d, password shown: %v", path, rec.Code, strings.Contains(rec.Body.String(), secret))
		}
	}
	// The other way in: masked there, restored on save.
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/settings/notifications",
		strings.NewReader(`{"alerting":{"Enabled":true,"EmailUser":"alerts@example.com","EmailPassword":"`+masked+`"}}`)))
	if rec.Code != 200 || a() != want {
		t.Errorf("notification settings: %d, %q", rec.Code, a())
	}
	if file, err := os.ReadFile(s.configPath); err != nil || !strings.Contains(string(file), secret) {
		t.Errorf("the file lost the password: %v", err)
	}
}
