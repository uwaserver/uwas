package domainutil

import (
	"github.com/uwaserver/uwas/internal/config"
	"testing"
)

func TestImplicitWWWIDNAF73909(t *testing.T) {
	d := config.Domain{Host: "www.xn--bcher-kva.example", Type: "redirect", Redirect: config.RedirectConfig{Target: "https://xn--bcher-kva.example", Status: 301}}
	if !IsImplicitWWWRedirectForDomains(d, []config.Domain{{Host: "bücher.example", Type: "static"}}) {
		t.Fatal("equivalent IDN site's implicit www redirect was not recognized")
	}
}
