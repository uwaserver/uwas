package selfupdate

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F73370: any failure of /releases/latest, not only "there is none" (404), made
// the update check offer the newest entry of /releases, a pre-release included.
func TestCheckUpdateOffersPrereleaseOnlyWithoutARelease(t *testing.T) {
	status := http.StatusNotFound
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/latest") {
			w.WriteHeader(status)
			w.Write([]byte(`{"message":"API rate limit exceeded"}`))
			return
		}
		w.Write([]byte(`[{"tag_name":"v2.0.0-rc.1","prerelease":true}]`))
	}))
	defer srv.Close()
	old := githubAPIBase
	githubAPIBase = srv.URL
	defer func() { githubAPIBase = old }()

	if info, err := CheckUpdate("1.0.0"); err != nil || info.LatestVersion != "2.0.0-rc.1" {
		t.Fatalf("control: %+v, %v", info, err)
	}
	t.Log("CONTROL OK")
	for _, status = range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusBadGateway} {
		info, err := CheckUpdate("1.0.0")
		if err == nil {
			t.Errorf("PROBLEM CONFIRMED: latest answered %d: EXPECTED an error ACTUAL update to %s offered", status, info.LatestVersion)
		} else if !strings.Contains(err.Error(), "API rate limit exceeded") {
			t.Errorf("PROBLEM CONFIRMED: EXPECTED GitHub's reason ACTUAL %v", err)
		}
	}
}
