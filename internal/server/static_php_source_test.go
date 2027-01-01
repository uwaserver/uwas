package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// Sites that do not run PHP gave out the source of .php files.
func TestSitesWithoutPHPDoNotGiveOutSource(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"wp-config.php": "hunter2", "UP.PHP": "hunter2", "a.txt": "text"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	off := config.SSLConfig{Mode: "off"}
	s := New(&config.Config{
		Global: config.GlobalConfig{WorkerCount: "1", MaxConnections: 100, WebRoot: root},
		Domains: []config.Domain{
			{Host: "static.test", Type: "static", Root: root, SSL: off},
			{Host: "spa.test", Type: "static", Root: root, SSL: off, TryFiles: []string{"$uri", "/index.html"}},
			{Host: "loc.test", Type: "static", Root: t.TempDir(), SSL: off, Locations: []config.LocationConfig{{Match: "/f/", Root: root}}},
		},
	}, logger.New("error", "text"))
	for _, url := range []string{"http://static.test/", "http://spa.test/", "http://loc.test/f/"} {
		for name, want := range map[string]int{"wp-config.php": 403, "UP.PHP": 403, "a.txt": 200} {
			rec := httptest.NewRecorder()
			s.handleRequest(rec, httptest.NewRequest(http.MethodGet, url+name, nil))
			if rec.Code != want || strings.Contains(rec.Body.String(), "hunter2") {
				t.Errorf("GET %s%s = %d %q, want %d", url, name, rec.Code, rec.Body.String(), want)
			}
		}
	}
}
