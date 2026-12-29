package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
)

// F73031: /phpinfo.php/x runs /phpinfo.php with PATH_INFO /x, so the file-probe
// rule has to see through the extra path.
func TestWAFFileProbeSeesPathInfo(t *testing.T) {
	log := logger.New("error", "text")
	waf := DomainWAFGuard(log, nil, nil, nil)
	h := SecurityGuard(log, nil, nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		waf(w, r)
	}))
	for uri, want := range map[string]int{
		"/phpinfo.php": 403, "/phpinfo.php/x": 403, "/sub/phpinfo.php/x/y?a=1": 403,
		"/wp-config.php/x": 403, "/.git/h.php/x": 403,
		"/phpinfo.phpx": 200, "/my-phpinfo.php/x": 200, "/blog/index.php/posts/1": 200,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", uri, nil))
		if rec.Code != want {
			t.Errorf("%s: status %d, want %d", uri, rec.Code, want)
		}
	}
}
