package admin

import (
	"reflect"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/firewall"
)

// #174: the status names the UWAS web ports an active firewall does not allow.
func TestMissingWebPorts(t *testing.T) {
	g := config.GlobalConfig{HTTPListen: ":80", HTTPSListen: ":443"}
	st := firewall.Status{Active: true, Rules: []firewall.Rule{
		{Action: "ALLOW", Port: "80", Proto: "tcp", From: "Anywhere"},
	}}
	if got := missingWebPorts(st, g); !reflect.DeepEqual(got, []string{"443/tcp"}) {
		t.Fatalf("missing = %v, want [443/tcp]", got)
	}
	st.Rules = append(st.Rules, firewall.Rule{Action: "ALLOW", Port: "443", Proto: "tcp", From: "Anywhere"})
	if got := missingWebPorts(st, g); len(got) != 0 {
		t.Fatalf("missing = %v, want none", got)
	}
	st.Active = false
	st.Rules = nil
	if got := missingWebPorts(st, g); len(got) != 0 {
		t.Fatalf("inactive firewall reported %v", got)
	}
	st.Active = true
	if got := missingWebPorts(st, config.GlobalConfig{HTTPListen: "127.0.0.1:8080", HTTPSListen: ":443"}); !reflect.DeepEqual(got, []string{"443/tcp"}) {
		t.Fatalf("loopback listener must be skipped: %v", got)
	}
}
