package apps

import (
	"gopkg.in/yaml.v3"
	"testing"
)

func TestEnvYAMLF73873(t *testing.T) {

	var c EnvMap
	if err := yaml.Unmarshal([]byte("not-a-map"), &c); err == nil {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	var standard map[string]string
	input := []byte("\"null\"")
	if err := yaml.Unmarshal(input, &standard); err == nil {
		t.Fatal("standard accepted invalid scalar")
	}
	err := yaml.Unmarshal(input, &c)
	t.Log("EXPECTED: YAML map type error ACTUAL:", err)
	if err == nil {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
func TestEnvYAMLF73874(t *testing.T) {

	var control App
	if err := yaml.Unmarshal([]byte("name: demo\nruntime: node\nenv:\n  APP_MODE: production\n"), &control); err != nil || control.Env.Get("APP_MODE") != "production" {
		t.Fatal("control", err)
	}
	t.Log("CONTROL OK")
	input := []byte("name: demo\nruntime: node\ndescription: &envkey APP_MODE\nenv:\n  ? *envkey\n  : production\n")
	var standard struct{ Env map[string]string }
	if err := yaml.Unmarshal(input, &standard); err != nil || standard.Env["APP_MODE"] != "production" {
		t.Fatal("standard alias", err, standard)
	}
	var got App
	if err := yaml.Unmarshal(input, &got); err != nil {
		t.Fatal(err)
	}
	actual := got.Env.Get("APP_MODE")
	t.Log("EXPECTED: APP_MODE=production ACTUAL:", got.Env.Map())
	if actual != "production" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
