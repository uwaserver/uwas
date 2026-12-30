package cli

import (
	"strings"
	"testing"
)

func TestApacheIdentityF73900(t *testing.T) {

	control, _, err := apacheConvert(t, "<VirtualHost *:80>\nServerName plain.test\nDocumentRoot /srv/plain\n</VirtualHost>\n")
	if err != nil || !strings.Contains(control, "plain.test") {
		t.Fatal("control", err, control)
	}

	src := "<VirtualHost *:80>\nDocumentRoot /srv/anon\n</VirtualHost>\n<VirtualHost *:80>\nServerName example.com\nDocumentRoot /srv/real\n</VirtualHost>\n"
	out, cfg, err := apacheConvert(t, src)
	ok := err == nil && cfg != nil && len(cfg.Domains) == 2
	if !ok {
		t.Fatal("Apache output contract differs", out)
	}
}
func TestApacheIdentityF73901(t *testing.T) {

	control, _, err := apacheConvert(t, "<VirtualHost *:80>\nServerName plain.test\nDocumentRoot /srv/plain\n</VirtualHost>\n")
	if err != nil || !strings.Contains(control, "plain.test") {
		t.Fatal("control", err, control)
	}

	src := "<VirtualHost *:80>\nServerName xn--bcher-kva.example\nDocumentRoot /srv/a\n</VirtualHost>\n<VirtualHost *:443>\nServerName bücher.example\nDocumentRoot /srv/a\n</VirtualHost>\n"
	out, cfg, err := apacheConvert(t, src)
	ok := err == nil && cfg != nil && len(cfg.Domains) == 1
	if !ok {
		t.Fatal("canonical vhost identity differs", out)
	}
}
func TestApacheIdentityF73902(t *testing.T) {

	control, _, err := apacheConvert(t, "<VirtualHost *:80>\nServerName plain.test\nDocumentRoot /srv/plain\n</VirtualHost>\n")
	if err != nil || !strings.Contains(control, "plain.test") {
		t.Fatal("control", err, control)
	}

	src := "<VirtualHost *:80>\nServerName a.test\nProxyPass / balancer://c/\n</VirtualHost>\n<Proxy balancer://c>\nBalancerMember http://127.0.0.1:8001 loadfactor=2.25\n</Proxy>\n"
	out, _, err := apacheConvert(t, src)
	if err != nil {
		t.Fatal(err)
	}
	ok := strings.Contains(out, "WARNING") && strings.Contains(out, "loadfactor=2.25")
	if !ok {
		t.Fatal("Apache output contract differs", out)
	}
}
