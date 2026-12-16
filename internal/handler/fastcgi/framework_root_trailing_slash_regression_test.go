package fastcgi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/router"
)

// F72747: frameworkProjectRoot must clean trailing slashes before taking filepath.Dir.
func TestFrameworkProjectRootTrailingSlash(t *testing.T) {
	ctx := &router.RequestContext{
		DocumentRoot: "/srv/app/public/",
		Request:      httptest.NewRequest(http.MethodGet, "/", nil),
	}
	env := BuildEnv(ctx, "/srv/app/public/index.php", "/index.php", "", nil, 0)
	if !strings.Contains(env["PHP_ADMIN_VALUE"], "/srv/app/:") {
		t.Fatalf("expected /srv/app/ in open_basedir, got %q", env["PHP_ADMIN_VALUE"])
	}

	sharedCtx := &router.RequestContext{
		DocumentRoot: "/var/www/html/",
		Request:      httptest.NewRequest(http.MethodGet, "/", nil),
	}
	sharedEnv := BuildEnv(sharedCtx, "/var/www/html/index.php", "/index.php", "", nil, 0)
	if strings.Contains(sharedEnv["PHP_ADMIN_VALUE"], ":/var/www/:") || strings.Contains(sharedEnv["PHP_ADMIN_VALUE"], "= /var/www/:") {
		t.Fatalf("shared web base /var/www/ must not be admitted: %q", sharedEnv["PHP_ADMIN_VALUE"])
	}
}
