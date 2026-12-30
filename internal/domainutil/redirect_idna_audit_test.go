package domainutil

import (
	"github.com/uwaserver/uwas/internal/config"
	"testing"
)

func TestRedirectIDNAF73881(t *testing.T) {
	control := []config.Domain{NewCanonicalRedirectAliasDomain("alias.test", "site.test", 301, true)}
	UpsertCanonicalRedirectAliasDomains(&control, -1, []string{"ALIAS.test."}, "site.test", 302, true)
	if len(control) != 1 || control[0].Redirect.Status != 302 {
		t.Fatal("control", control)
	}
	domains := []config.Domain{NewCanonicalRedirectAliasDomain("bücher.example", "site.test", 301, true)}
	UpsertCanonicalRedirectAliasDomains(&domains, -1, []string{"xn--bcher-kva.example"}, "site.test", 302, true)
	t.Log("EXPECTED: one updated IDN alias ACTUAL:", len(domains))
	if len(domains) != 1 {
		t.Error("duplicate logical alias")
	}
	d := NewCanonicalRedirectAliasDomain("alias.test", "bücher.example", 301, true)
	same := IsCanonicalRedirectAliasDomain(d, "alias.test", "xn--bcher-kva.example")
	t.Log("EXPECTED: equivalent IDN target recognized ACTUAL:", same)
	if !same {
		t.Error("equivalent target missed")
	}
	apex := config.Domain{Host: "bücher.example", Type: "redirect", Redirect: config.RedirectConfig{Target: "https://www.xn--bcher-kva.example"}}
	implicit := IsCanonicalRedirectAliasDomain(apex, "www.xn--bcher-kva.example", "xn--bcher-kva.example")
	t.Log("EXPECTED: explicit apex redirect not implicit ACTUAL:", implicit)
	if implicit {
		t.Error("explicit apex misclassified")
	}

}
