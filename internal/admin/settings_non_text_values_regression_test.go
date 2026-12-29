package admin

import (
	"strings"
	"testing"
)

// F73534: a text setting given as null, a list or an object was saved as Go
// prints it: "<nil>", "[10.0.0.0/8]", "map[...]".
func TestSettingsPutRefusesNonTextValues(t *testing.T) {
	s := settingsTestServer(t)
	s.config.Global.WebRoot = "/srv/www"
	if code, body := putSettingsStatus(s, `{"global.admin.branding.name":"Panel","global.alerting.telegram_chat_id":-1001234567890}`); code != 200 ||
		s.config.Global.Admin.Branding.Name != "Panel" || s.config.Global.Alerting.TelegramChatID != "-1001234567890" {
		t.Fatalf("control: %d %s", code, body)
	}
	for _, c := range []struct{ key, val string }{
		{"global.web_root", `null`},
		{"global.alerting.webhook_url", `null`},
		{"global.admin.branding.name", `{"a":1}`},
		{"global.admin.oauth.allowed_emails", `["a@x.test"]`},
	} {
		code, body := putSettingsStatus(s, `{"`+c.key+`":`+c.val+`}`)
		if code != 400 || !strings.Contains(body, c.key) {
			t.Errorf("%s = %s: %d %s, want 400 naming the key", c.key, c.val, code, body)
		}
	}
	g := s.config.Global
	if g.WebRoot != "/srv/www" || g.Alerting.WebhookURL != "" || g.Admin.Branding.Name != "Panel" || len(g.Admin.OAuth.AllowedEmails) != 0 {
		t.Errorf("stored: %q %q %q %q", g.WebRoot, g.Alerting.WebhookURL, g.Admin.Branding.Name, g.Admin.OAuth.AllowedEmails)
	}
}

// F73536: the DNS provider is a free text field, and a name written otherwise
// than the server knows it was saved and did nothing: no DNS page, no wildcard
// certificates.
func TestSettingsPutDNSProviderName(t *testing.T) {
	s := settingsTestServer(t)
	for val, want := range map[string]string{"cloudflare": "cloudflare", " Hetzner ": "hetzner", "Route53": "route53", "": ""} {
		if code, body := putSettingsStatus(s, `{"global.acme.dns_provider":"`+val+`"}`); code != 200 || s.config.Global.ACME.DNSProvider != want {
			t.Errorf("%q: %d %s, stored %q, want %q", val, code, body, s.config.Global.ACME.DNSProvider, want)
		}
	}
	s.config.Global.ACME.DNSProvider = "cloudflare"
	if code, body := putSettingsStatus(s, `{"global.acme.dns_provider":"godaddy"}`); code != 400 || !strings.Contains(body, "digitalocean") {
		t.Errorf("unknown provider: %d %s, want 400 with the known names", code, body)
	}
	if got := s.config.Global.ACME.DNSProvider; got != "cloudflare" {
		t.Errorf("a refused name was stored: %q", got)
	}
}
