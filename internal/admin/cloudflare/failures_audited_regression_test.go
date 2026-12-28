package cloudflare

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type f73417Deps struct {
	*tsDeps
	err    error
	failed map[string]int
	passed map[string]int
}

func (d *f73417Deps) RecordAudit(_ *http.Request, action, _ string, ok bool) {
	if ok {
		d.passed[action]++
	} else {
		d.failed[action]++
	}
}
func (d *f73417Deps) PurgeCache(string, string, bool) error { return d.err }
func (d *f73417Deps) TunnelStart(string, string) error      { return d.err }
func (d *f73417Deps) TunnelStop(string) error               { return d.err }

// F73417: the audit log is documented to hold all admin actions, but a cache
// purge, a tunnel creation, start or stop that failed was not in it.
func TestCloudflareFailuresAreAudited(t *testing.T) {
	for _, tc := range []struct {
		action, body string
		h            func(*Handler) http.HandlerFunc
	}{
		{"cloudflare.cache.purge", `{"everything":true}`, func(h *Handler) http.HandlerFunc { return h.CachePurge }},
		{"cloudflare.tunnel.create", `{"name":"n","hostname":"n.example.com","local_target":"http://localhost:80"}`, func(h *Handler) http.HandlerFunc { return h.TunnelCreate }},
		{"cloudflare.tunnel.start", "", func(h *Handler) http.HandlerFunc { return h.TunnelStart }},
		{"cloudflare.tunnel.stop", "", func(h *Handler) http.HandlerFunc { return h.TunnelStop }},
	} {
		for _, err := range []error{nil, errors.New("boom")} {
			d := &f73417Deps{tsDeps: newTSDeps(&State{Connected: true, Token: "t", AccountID: "a", Tunnels: []Tunnel{{ID: "t1", Name: "one", Hostname: "one.example.com", ConnectorToken: "c"}}}),
				err: err, failed: map[string]int{}, passed: map[string]int{}}
			d.createFn = func(name, hostname string) (Tunnel, error) {
				return Tunnel{ID: "t2", Name: name, Hostname: hostname}, err
			}
			rec := httptest.NewRecorder()
			tc.h(New(d))(rec, tsReq(http.MethodPost, tc.body, "t1"))
			if err == nil {
				if rec.Code != 200 || d.passed[tc.action] != 1 || len(d.failed) != 0 {
					t.Fatalf("control: %s: %d %s %v %v", tc.action, rec.Code, rec.Body, d.passed, d.failed)
				}
				t.Log("CONTROL OK")
			} else if rec.Code < 500 || d.passed[tc.action] != 0 {
				t.Fatalf("%s: %d %s %v", tc.action, rec.Code, rec.Body, d.passed)
			} else if d.failed[tc.action] != 1 {
				t.Errorf("PROBLEM CONFIRMED: %s failed: EXPECTED one failed audit entry ACTUAL %v", tc.action, d.failed)
			}
		}
	}
}
