package fastcgi

import (
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/router"
)

// F73032: RFC 3875 4.1.7 — QUERY_STRING is always defined, empty when the URL
// has no query. Left out, $_SERVER['QUERY_STRING'] was undefined in PHP.
func TestBuildEnvAlwaysSetsQueryString(t *testing.T) {
	for uri, want := range map[string]string{"/index.php": "", "/index.php?": "", "/index.php?a=1": "a=1"} {
		ctx := router.AcquireContext(httptest.NewRecorder(), httptest.NewRequest("GET", uri, nil))
		env := BuildEnv(ctx, "/w/index.php", "/index.php", "", nil, 0)
		if got, ok := env["QUERY_STRING"]; !ok || got != want {
			t.Errorf("%s: QUERY_STRING = %q, present %v; want %q", uri, got, ok, want)
		}
		if _, ok := env["CONTENT_LENGTH"]; ok {
			t.Errorf("%s: CONTENT_LENGTH sent without a body", uri)
		}
		router.ReleaseContext(ctx)
	}
}
