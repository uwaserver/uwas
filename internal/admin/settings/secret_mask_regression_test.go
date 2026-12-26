package settings

import (
	"strings"
	"testing"
)

// F72765: OAuth client secrets returned masked by SettingsGet must be
// recognized by isSettingsSecretKey so SettingsPut does not overwrite them
// with the mask string.
func TestSettingsSecretKeysIncludeOAuth(t *testing.T) {
	for _, k := range []string{
		"global.admin.oauth.google_client_secret",
		"global.admin.oauth.github_client_secret",
	} {
		if !isSettingsSecretKey(k) {
			t.Fatalf("isSettingsSecretKey(%q) = false, want true", k)
		}
	}
}

// F72766: rawSecretKeys must include access_key_id so ConfigRawGet masks
// acme.dns_credentials.access_key_id.
func TestRawSecretKeysMaskAccessKeyID(t *testing.T) {
	raw := "acme:\n  dns_credentials:\n    access_key_id: AKIAEXAMPLE\n    secret_access_key: SECRETEXAMPLE\n"
	masked := raw
	for _, key := range rawSecretKeys {
		masked = maskYAMLValue(masked, key)
	}
	if strings.Contains(masked, "AKIAEXAMPLE") {
		t.Fatalf("access_key_id survived masking in ConfigRawGet:\n%s", masked)
	}
}
