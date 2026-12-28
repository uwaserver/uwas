package domain

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/domainutil"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// F73503: with the first detected PHP version disabled, a new PHP site was
// offered that version, refused, and left without a worker, although another
// enabled version was installed.
func TestAddPHPSiteSkipsDisabledVersion(t *testing.T) {
	for _, first := range []bool{false, true} { // control: 8.1 enabled
		deps := newAddAliasDeps(t)
		deps.php = phpmanager.New(logger.New("error", "text"))
		t.Cleanup(deps.php.StopAll)
		deps.php.SetInstallationsForTesting([]phpmanager.PHPInstall{
			{Version: "8.1.30", Binary: "/nonexistent/php-cgi8.1", SAPI: "cgi-fcgi", Disabled: first},
			{Version: "8.4.19", Binary: "/nonexistent/php-cgi8.4", SAPI: "cgi-fcgi"},
		})
		if w := deps.post(New(deps).Add, "", `{"host":"shop.example","type":"php","ssl":{"mode":"off"}}`); w.Code != http.StatusCreated {
			t.Fatalf("add: %d %s", w.Code, w.Body)
		}
		want := "8.1.30"
		if first {
			want = "8.4.19"
		}
		got := ""
		for _, i := range deps.php.GetDomainInstances() {
			got = i.Version
		}
		if got != want {
			t.Errorf("8.1 disabled=%v: site assigned PHP %q, want %q", first, got, want)
		}
	}
}

// F73504: redirect aliases of a site ("redirect www and old names here") kept
// pointing at the old hostname after a rename, which no longer answers.
func TestRenameRetargetsRedirectAliases(t *testing.T) {
	alias := domainutil.NewCanonicalRedirectAliasDomain("alias.example", "old.example", http.StatusFound, true)
	path := domainutil.NewCanonicalRedirectAliasDomain("path.example", "old.example", http.StatusFound, true)
	path.Redirect.Target = "https://old.example/shop"
	other := domainutil.NewCanonicalRedirectAliasDomain("else.example", "third.example", http.StatusFound, true)
	www := domainutil.NewCanonicalRedirectAliasDomain("www.old.example", "old.example", http.StatusMovedPermanently, true)
	www.Host = "www.old.example" // the constructor drops the www
	deps := newAddAliasDeps(t, alias, staticSite("old.example"), path, other, www)
	deps.cfg.Domains[1].Root = deps.web + "/old.example"
	r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"host":"new.example"}`))
	r.SetPathValue("host", "old.example")
	w := httptest.NewRecorder()
	New(deps).Update(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	want := map[string]string{
		"alias.example": "https://new.example",
		"path.example":  "https://old.example/shop", // written by hand: left alone
		"else.example":  "https://third.example",
		// The old name's www record follows, for visitors with old links.
		"www.old.example": "https://new.example",
	}
	var got config.Domain
	for _, d := range deps.ConfigDomains() {
		if t2, ok := want[d.Host]; ok && d.Redirect.Target != t2 {
			t.Errorf("%s redirects to %q, want %q", d.Host, d.Redirect.Target, t2)
		}
		if d.Host == "alias.example" {
			got = d
		}
	}
	if got.Redirect.Status != http.StatusFound || !got.Redirect.PreservePath {
		t.Errorf("alias settings changed: %+v", got.Redirect)
	}
}
