package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// F72736: RateLimiter.clientIP must match RealIPDynamic on loopback/unspecified
// XFF rejection and X-Real-IP fallback when XFF disagrees.
func TestRateLimiterClientIPMatchesRealIPDynamic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rl := NewRateLimiter(ctx, 1, time.Minute)
	rl.SetTrustedProxies([]string{"10.0.0.0/8"})
	defer rl.Stop()

	trust := &RealIPTrust{}
	trust.Set([]string{"10.0.0.0/8"})

	run := func(r *http.Request) string {
		var key string
		RealIPDynamic(trust)(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			key = rl.Key(req)
		})).ServeHTTP(httptest.NewRecorder(), r)
		return key
	}

	r1 := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	r1.RemoteAddr = "10.0.0.1:1234"
	r1.Header.Set("X-Forwarded-For", "127.0.0.1")
	if got := run(r1); got != "10.0.0.1" {
		t.Errorf("loopback XFF key = %q, want 10.0.0.1", got)
	}

	r2 := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	r2.RemoteAddr = "10.0.0.1:1235"
	r2.Header.Set("X-Forwarded-For", "unknown")
	r2.Header.Set("X-Real-IP", "198.51.100.2")
	if got := run(r2); got != "10.0.0.1" {
		t.Errorf("disagreeing X-Real-IP key = %q, want 10.0.0.1", got)
	}
}

// F72737: geoExtractIP must parse bare-IP RemoteAddr without port.
func TestGeoIPGuardHandlesBareRemoteAddr(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "geoip.json")
	if err := os.WriteFile(dbPath, []byte(`{"203.0.113.0/24": "RU"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	guard := GeoIPGuard(GeoIPConfig{BlockedCountries: []string{"RU"}, DBPath: dbPath})

	req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	req.RemoteAddr = "203.0.113.5"
	rec := httptest.NewRecorder()
	if guard(rec, req) || rec.Code != http.StatusForbidden {
		t.Fatalf("bare IP 203.0.113.5 failed open: code=%d", rec.Code)
	}
}

// F72738: BotGuard must not exempt subpaths under /sitemap*.xml.
func TestBotGuardDoesNotExemptSitemapSubpaths(t *testing.T) {
	h := BotGuard(logger.New("error", "text"), nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for _, p := range []string{"/sitemap.xml/wp-login.php", "/sitemap/.xml/admin"} {
		req := httptest.NewRequest(http.MethodGet, "http://example.com"+p, nil)
		req.RemoteAddr = "203.0.113.5:1234"
		req.Header.Set("User-Agent", "sqlmap/1.7")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s got %d, want 403", p, rec.Code)
		}
	}
	reqOK := httptest.NewRequest(http.MethodGet, "http://example.com/sitemap.xml", nil)
	reqOK.RemoteAddr = "203.0.113.5:1234"
	reqOK.Header.Set("User-Agent", "sqlmap/1.7")
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Errorf("/sitemap.xml got %d, want 200", recOK.Code)
	}
}
