package settings

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/uwaserver/uwas/internal/config"
)

const rawListHead = "global:\n  web_root: /var/www\n  admin:\n    enabled: false\n  webhooks:\n"
const rawHookA = "    - url: https://a.example/h\n      headers:\n        Authorization: HEAD-A\n      secret: SECRET-A\n"
const rawHookB = "    - url: https://b.example/h\n      headers:\n        Authorization: HEAD-B\n      secret: SECRET-B\n"
const rawSiteA = "  - host: a.example\n    type: static\n    root: /var/www/a\n    webhook_secret: SITE-A\n"
const rawSiteB = "  - host: b.example\n    type: static\n    root: /var/www/b\n    webhook_secret: SITE-B\n"

// rawEdit opens disk in the raw editor, applies edit to the masked text and
// saves it. It returns the save status, the file afterwards and the text shown.
func rawEdit(t *testing.T, disk string, edit func(string) string) (int, string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(path, []byte(disk), 0o600); err != nil {
		t.Fatal(err)
	}
	h := New(&loadDeps{path: path})
	rec := httptest.NewRecorder()
	h.ConfigRawGet(rec, httptest.NewRequest("GET", "/", nil))
	var shown struct{ Content string }
	if err := json.Unmarshal(rec.Body.Bytes(), &shown); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ConfigRawPut(rec, httptest.NewRequest("PUT", "/", strings.NewReader(`{"content":`+jsonQuote(edit(shown.Content))+`}`)))
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Code, string(out), shown.Content
}

func rawSecretsOf(t *testing.T, content string) string {
	t.Helper()
	var c config.Config
	if err := yaml.Unmarshal([]byte(content), &c); err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, w := range c.Global.Webhooks {
		s = append(s, w.URL+"="+w.Secret+"/"+w.Headers["Authorization"])
	}
	for _, d := range c.Domains {
		s = append(s, d.Host+"="+d.WebhookSecret)
	}
	return strings.Join(s, " ")
}

// F72839: masked secrets inside lists were restored by position, so removing,
// adding or moving one webhook or domain gave the others their neighbour's
// secret, and a mask with no original was saved as the secret itself.
func TestConfigRawPutKeepsListSecretsWithTheirItem(t *testing.T) {
	const a, b = "https://a.example/h=SECRET-A/HEAD-A", "https://b.example/h=SECRET-B/HEAD-B"
	const sa, sb = "a.example=SITE-A", "b.example=SITE-B"
	cut := func(s, from, to string) string {
		i := strings.Index(s, from)
		if i < 0 {
			t.Fatalf("%q not in\n%s", from, s)
		}
		if to == "" {
			return s[:i]
		}
		return s[:i] + s[i+strings.Index(s[i:], to):]
	}
	disk := rawListHead + rawHookA + rawHookB + "domains:\n" + rawSiteA + rawSiteB
	tests := []struct {
		name string
		edit func(string) string
		want string // "" = refused, file unchanged
	}{
		{"untouched", func(s string) string { return s }, a + " " + b + " " + sa + " " + sb},
		{"first removed", func(s string) string {
			return cut(cut(s, "    - url: https://a", "    - url: https://b"), "  - host: a", "  - host: b")
		}, b + " " + sb},
		{"last removed", func(s string) string {
			return cut(cut(s, "    - url: https://b", "domains:"), "  - host: b", "")
		}, a + " " + sa},
		{"new one in front", func(s string) string {
			return strings.Replace(s, "domains:\n", "domains:\n  - host: n.example\n    type: static\n    root: /var/www/n\n    webhook_secret: NEW\n", 1)
		}, a + " " + b + " n.example=NEW " + sa + " " + sb},
		{"renamed", func(s string) string {
			return strings.Replace(strings.Replace(s, "host: b.example", "host: c.example", 1), "https://a.example/h", "https://c.example/h", 1)
		}, "https://c.example/h=SECRET-A/HEAD-A " + b + " " + sa + " c.example=SITE-B"},
		{"copied with its mask", func(s string) string {
			return s + "  - host: c.example\n    type: static\n    root: /var/www/c\n    webhook_secret: \"********\"\n"
		}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out, _ := rawEdit(t, disk, tt.edit)
			if tt.want == "" {
				if code != 400 || out != disk {
					t.Fatalf("status %d, file changed=%v; want 400 and the file unchanged", code, out != disk)
				}
				return
			}
			if got := rawSecretsOf(t, out); code != 200 || got != tt.want {
				t.Errorf("status %d\n got %s\nwant %s", code, got, tt.want)
			}
		})
	}
}

// F72841: a secret that is the first key of a list item, one with a quoted key,
// and webhook headers in a list not indented below "webhooks:" were shown in
// clear by the raw editor.
func TestConfigRawGetMasksEveryListStyle(t *testing.T) {
	disk := strings.Replace(rawListHead, "  admin:\n", "  admin:\n    \"api_key\": QUOTED-KEY\n", 1) +
		"  - url: https://a.example/h\n    headers:\n      Authorization: HEAD-A\n" +
		"  - secret: SECRET-B\n    url: https://b.example/h\n"
	code, out, shown := rawEdit(t, disk, func(s string) string { return s })
	for _, s := range []string{"QUOTED-KEY", "HEAD-A", "SECRET-B"} {
		if strings.Contains(shown, s) {
			t.Errorf("%s shown in clear:\n%s", s, shown)
		}
	}
	if got := rawSecretsOf(t, out); code != 200 || got != "https://a.example/h=/HEAD-A https://b.example/h=SECRET-B/" || !strings.Contains(out, "QUOTED-KEY") {
		t.Errorf("round trip: status %d, %s\n%s", code, got, out)
	}
}
