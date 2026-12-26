package settings

import (
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/uwaserver/uwas/internal/config"
)

func rawDecode(t *testing.T, content string) config.Config {
	t.Helper()
	var c config.Config
	if err := yaml.Unmarshal([]byte(content), &c); err != nil {
		t.Fatalf("%v:\n%s", err, content)
	}
	return c
}

const rawFormsHead = "# main config\nglobal:\n  web_root: /var/www # sites\n"

// F73011: masking works on lines, so a secret in flow style, on the
// continuation lines of a multi-line value, or a basic-auth password hash was
// sent to the browser in clear text.
func TestRawEditorMasksSecretsInEveryYAMLForm(t *testing.T) {
	for name, tc := range map[string]struct {
		disk    string
		secrets []string
	}{
		"control: block style": {rawFormsHead + "  admin:\n    enabled: false\n    api_key: LEAK1\n", []string{"LEAK1"}},
		"flow mapping": {rawFormsHead + "  admin: {enabled: false}\n  backup:\n    s3: {bucket: b, access_key: LEAK1, secret_key: \"LEAK2\"}\n",
			[]string{"LEAK1", "LEAK2"}},
		"flow mapping over lines": {rawFormsHead + "  admin: {\n    enabled: false,\n    api_key: LEAK1, pin_code: \"123987\" }\n", []string{"LEAK1", "123987"}},
		"flow webhooks": {rawFormsHead + "  admin:\n    enabled: false\n  webhooks:\n    - {url: https://a.example/h, headers: {Authorization: Bearer LEAK1}, secret: LEAK2}\n",
			[]string{"LEAK1", "LEAK2"}},
		"flow headers":           {rawFormsHead + "  admin:\n    enabled: false\n  webhooks:\n    - url: https://a.example/h\n      headers: {X-Key: LEAK1}\n", []string{"LEAK1"}},
		"literal block":          {rawFormsHead + "  admin:\n    enabled: false\n    tls_key: |\n      -----BEGIN KEY-----\n      LEAK1\n      -----END KEY-----\n", []string{"LEAK1"}},
		"folded block":           {rawFormsHead + "  admin:\n    enabled: false\n    api_key: >-\n      LEAK1\n      LEAK2\n", []string{"LEAK1", "LEAK2"}},
		"quoted over lines":      {rawFormsHead + "  admin:\n    enabled: false\n    api_key: \"LEAK1\n      LEAK2\"\n", []string{"LEAK1", "LEAK2"}},
		"plain over lines":       {rawFormsHead + "  admin:\n    enabled: false\n    api_key: LEAK1\n      LEAK2\n", []string{"LEAK1", "LEAK2"}},
		"value on the next line": {rawFormsHead + "  admin:\n    enabled: false\n    api_key:\n      LEAK1\n", []string{"LEAK1"}},
		"flow recovery codes":    {rawFormsHead + "  admin:\n    enabled: false\n    recovery_codes: [LEAK1, LEAK2]\n", []string{"LEAK1", "LEAK2"}},
		"basic auth users": {rawFormsHead + "  admin:\n    enabled: false\ndomains:\n  - host: a.example\n    type: static\n    root: /var/www/a\n    ssl:\n      mode: \"off\"\n" +
			"    basic_auth:\n      enabled: true\n      users:\n        admin: $2a$10$LEAK1\n    locations:\n      - match: /x/\n        basic_auth:\n          enabled: true\n          users: {admin: \"$2a$10$LEAK2\"}\n",
			[]string{"LEAK1", "LEAK2"}},
	} {
		t.Run(name, func(t *testing.T) {
			code, after, shown := rawEdit(t, tc.disk, func(s string) string {
				return strings.Replace(s, "/var/www #", "/srv/www #", 1)
			})
			for _, s := range tc.secrets {
				if strings.Contains(shown, s) {
					t.Errorf("%s is shown in clear text:\n%s", s, shown)
				}
			}
			if !strings.Contains(shown, "# main config") || !strings.Contains(shown, "# sites") {
				t.Errorf("comments lost:\n%s", shown)
			}
			if code != 200 {
				t.Fatalf("save: status %d", code)
			}
			want := rawDecode(t, tc.disk)
			want.Global.WebRoot = "/srv/www"
			if got := rawDecode(t, after); !reflect.DeepEqual(got, want) {
				t.Errorf("saved config differs from the edit:\n%s", after)
			}
		})
	}
}

// A file whose secrets all sit on lines of their own is shown as written.
func TestRawEditorKeepsLayoutWithoutHiddenSecrets(t *testing.T) {
	disk := rawFormsHead + "\n  trusted_proxies: [ 10.0.0.1,  10.0.0.2 ]\n  admin:\n      enabled: false\n      api_key: 'LEAK1'   # rotate\n"
	_, after, shown := rawEdit(t, disk, func(s string) string { return s })
	if want := strings.Replace(disk, "'LEAK1'   # rotate", secretMask, 1); shown != want {
		t.Errorf("shown:\n%s\nwant:\n%s", shown, want)
	}
	if after != disk {
		t.Errorf("an unedited save changed the file:\n%s", after)
	}
}

// A location before the protected one is removed: each user keeps the hash of
// its own location, and a mask typed in flow style is refused, not stored.
func TestRawEditorBasicAuthUsersFollowTheirLocation(t *testing.T) {
	loc := func(match, hash string) string {
		return "      - match: " + match + "\n        basic_auth:\n          enabled: true\n          users:\n            admin: " + hash + "\n"
	}
	head := rawFormsHead + "  admin:\n    enabled: false\ndomains:\n  - host: a.example\n    type: static\n    root: /var/www/a\n    ssl:\n      mode: \"off\"\n    locations:\n"
	disk := head + loc("/a/", "$2a$10$HASHA") + loc("/b/", "$2a$10$HASHB")
	code, after, _ := rawEdit(t, disk, func(s string) string { return strings.Replace(s, loc("/a/", secretMask), "", 1) })
	if code != 200 {
		t.Fatalf("save: status %d", code)
	}
	l := rawDecode(t, after).Domains[0].Locations
	if len(l) != 1 || l[0].BasicAuth.Users["admin"] != "$2a$10$HASHB" {
		t.Errorf("/b/ did not keep its own hash:\n%s", after)
	}
	code, after, _ = rawEdit(t, disk, func(s string) string {
		return s + "    basic_auth: {enabled: true, users: {root: \"********\"}}\n"
	})
	if code != 400 || after != disk {
		t.Errorf("flow-style mask: status %d, want 400 and an unchanged file:\n%s", code, after)
	}
}
