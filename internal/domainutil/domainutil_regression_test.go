package domainutil

import (
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F72768: RemoveImplicitWWWRedirectDomains must not delete explicit apex
// redirects targeting www.host and must not mutate shared backing arrays.
func TestRemoveImplicitWWWRedirectDomainsPreservesApexAndSnapshot(t *testing.T) {
	orig := []config.Domain{
		{Host: "www.example.com", Type: string(config.DomainTypeStatic)},
		{Host: "example.com", Type: string(config.DomainTypeRedirect), Redirect: config.RedirectConfig{Target: "https://www.example.com"}},
	}
	snap := orig

	RemoveImplicitWWWRedirectDomains(&orig, "example.com", 0)
	if len(orig) != 2 || orig[1].Host != "example.com" {
		t.Fatalf("explicit apex redirect removed: %+v", orig)
	}
	if snap[1].Host != "example.com" {
		t.Fatalf("shared slice backing array mutated: %+v", snap)
	}
}
