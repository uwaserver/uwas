package migrate

import (
	"strings"
	"testing"
)

func TestAuditNginxF73811(t *testing.T) {
	run := func(src string) string {
		c, err := ParseNginx(strings.NewReader(src))
		_ = c
		if err != nil || len(c) != 1 {
			t.Fatal(err)
		}
		return c[0].Root + "|" + strings.Join(c[0].IndexFiles, ",")
	}
	if v := run("server {server_name a.test;root /srv;index home.html;}"); v != "/srv|home.html" {
		t.Fatal("control", v)
	}
	t.Log("CONTROL OK")
	v := run("http {root /srv;index home.html;server {server_name a.test;}}")
	t.Log("EXPECTED:", "/srv|home.html", "ACTUAL:", v)
	if v != "/srv|home.html" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
func TestAuditNginxF73812(t *testing.T) {
	run := func(src string) string {
		c, err := ParseNginx(strings.NewReader(src))
		_ = c
		if err != nil {
			return "ERROR"
		}
		if len(c) != 1 {
			return "MISSING"
		}
		return c[0].Root
	}
	if v := run("server {server_name a.test;root \"/srv/normal\";}"); v != "/srv/normal" {
		t.Fatal("control", v)
	}
	t.Log("CONTROL OK")
	v := run("server {server_name a.test;root \"/srv/a}b\";}")
	t.Log("EXPECTED:", "/srv/a}b", "ACTUAL:", v)
	if v != "/srv/a}b" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
func TestAuditNginxF73813(t *testing.T) {
	run := func(src string) string {
		c, err := ParseNginx(strings.NewReader(src))
		_ = c
		if err != nil {
			return "error"
		}
		return "ok"
	}
	if v := run("server {server_name a.test;}"); v != "ok" {
		t.Fatal("control", v)
	}
	t.Log("CONTROL OK")
	v := run("server {server_name a.test;")
	t.Log("EXPECTED:", "error", "ACTUAL:", v)
	if v != "error" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
