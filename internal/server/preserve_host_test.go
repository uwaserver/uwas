package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

func TestPreserveHostReachesUpstream(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.Host) }))
	defer up.Close()
	own := strings.TrimPrefix(up.URL, "http://")
	dom := func(host string, keep bool) config.Domain {
		return config.Domain{Host: host, Type: "proxy", SSL: config.SSLConfig{Mode: "off"},
			Proxy:     config.ProxyConfig{Upstreams: []config.Upstream{{Address: up.URL, Weight: 1}}, AllowPrivateUpstreams: true, PreserveHost: keep},
			Locations: []config.LocationConfig{{Match: "/loc/", ProxyPass: up.URL, PreserveHost: keep}}}
	}
	s := New(&config.Config{
		Global:  config.GlobalConfig{WorkerCount: "1", MaxConnections: 100},
		Domains: []config.Domain{dom("on.test", true), dom("off.test", false)},
	}, logger.New("error", "text"))
	for url, want := range map[string]string{
		"http://on.test/": "on.test", "http://on.test/loc/a": "on.test", "http://off.test/": own, "http://off.test/loc/a": own,
	} {
		rec := httptest.NewRecorder()
		s.handleRequest(rec, httptest.NewRequest(http.MethodGet, url, nil))
		if rec.Code != 200 || rec.Body.String() != want {
			t.Errorf("%s: upstream saw %d %q, want %q", url, rec.Code, rec.Body.String(), want)
		}
	}
}
