package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// F72962: list entries were matched by position, so removing or inserting one
// entry wrote the secrets of the entries behind it to disk in clear text and
// cut them off from their environment variables.
func TestPreserveEnvReferencesFollowsListEntries(t *testing.T) {
	t.Setenv("LST_A", "secret-aaa")
	t.Setenv("LST_B", "secret-bbb")
	t.Setenv("LST_C", "secret-ccc")
	t.Setenv("LST_HOST", "https://c.example")
	const prev = `global:
  webhooks:
    - url: https://a.example/hook
      secret: ${LST_A}
    - url: https://b.example/hook
      secret: ${LST_B}
    - url: ${LST_HOST}/hook
      secret: ${LST_C}
  admin:
    recovery_codes: ["${LST_A}", "${LST_B}"]
`
	hook := func(url, secret string) WebhookConfig { return WebhookConfig{URL: url, Secret: secret} }
	a := hook("https://a.example/hook", "secret-aaa")
	b := hook("https://b.example/hook", "secret-bbb")
	c := hook("https://c.example/hook", "secret-ccc")
	for _, tc := range []struct {
		name   string
		hooks  []WebhookConfig
		codes  []string
		refs   []string // in this order
		values []string // must be present as written
	}{
		{"control: unchanged", []WebhookConfig{a, b, c}, []string{"secret-aaa", "secret-bbb"},
			[]string{"${LST_A}", "${LST_B}", "secret: ${LST_C}"}, nil},
		{"control: url edited in place", []WebhookConfig{hook("https://new.example", "secret-aaa"), b}, nil,
			[]string{"secret: ${LST_A}", "secret: ${LST_B}"}, []string{"https://new.example"}},
		{"control: secret changed", []WebhookConfig{hook(a.URL, "rotated"), b}, nil,
			[]string{"secret: ${LST_B}"}, []string{"secret: rotated"}},
		{"first removed", []WebhookConfig{b, c}, []string{"secret-bbb"},
			[]string{"secret: ${LST_B}", "url: ${LST_HOST}/hook", "secret: ${LST_C}"}, nil},
		{"one inserted in front", []WebhookConfig{hook("https://n.example", "fresh"), a, b, c}, nil,
			[]string{"secret: ${LST_A}", "secret: ${LST_B}", "secret: ${LST_C}"}, []string{"secret: fresh"}},
		{"reordered", []WebhookConfig{c, a}, nil,
			[]string{"secret: ${LST_C}", "secret: ${LST_A}"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg Config
			cfg.Global.Webhooks = tc.hooks
			cfg.Global.Admin.RecoveryCodes = tc.codes
			written, err := yaml.Marshal(&cfg)
			if err != nil {
				t.Fatal(err)
			}
			got := string(PreserveEnvReferences([]byte(prev), written))
			if strings.Contains(got, "secret-") {
				t.Errorf("EXPECTED: no secret in the file; ACTUAL:\n%s", got)
			}
			// admin sorts before webhooks in the file; look at the list alone.
			_, rest, _ := strings.Cut(got, "webhooks:")
			for _, ref := range tc.refs {
				i := strings.Index(rest, ref)
				if i < 0 {
					t.Fatalf("missing %q (in order) in:\n%s", ref, got)
				}
				rest = rest[i+len(ref):]
			}
			for _, v := range tc.values {
				if !strings.Contains(got, v) {
					t.Errorf("lost the operator's %q in:\n%s", v, got)
				}
			}
			var again Config
			if err := yaml.Unmarshal([]byte(expandEnvVars(got)), &again); err != nil {
				t.Fatal(err)
			}
			for i, h := range again.Global.Webhooks {
				if h.URL != tc.hooks[i].URL || h.Secret != tc.hooks[i].Secret {
					t.Errorf("webhook %d reloads as %q/%q, want %q/%q", i, h.URL, h.Secret, tc.hooks[i].URL, tc.hooks[i].Secret)
				}
			}
		})
	}
}
