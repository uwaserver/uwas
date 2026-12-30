package config

import (
	"gopkg.in/yaml.v3"
	"testing"
)

func TestEnvReferenceStringEditF73880(t *testing.T) {
	t.Setenv("F73880_LABEL", "007")
	old := []byte("global:\n  admin:\n    branding:\n      name: ${F73880_LABEL}\n")
	save := func(name string) string {
		var cfg Config
		cfg.Global.Admin.Branding.Name = name
		b, e := yaml.Marshal(&cfg)
		if e != nil {
			t.Fatal(e)
		}
		out := PreserveEnvReferences(old, b)
		var loaded Config
		if e := yaml.Unmarshal([]byte(expandEnvVars(string(out))), &loaded); e != nil {
			t.Fatal(e)
		}
		return loaded.Global.Admin.Branding.Name
	}
	if got := save("New Label"); got != "New Label" {
		t.Fatal("control", got)
	}
	got := save("7")
	t.Log("EXPECTED: branding name7 ACTUAL:", got)
	if got != "7" {
		t.Fatalf("saved branding name = %q, want 7", got)
	}

}
