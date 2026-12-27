package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// goneAPI answers 404 for a tunnel or DNS record that no longer exists, as
// Cloudflare does; cfDelFakeAPI alone accepts such a delete.
type goneAPI struct{ *cfDelFakeAPI }

func (g goneAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/client/v4"), "/"), "/")
	if r.Method == "DELETE" && len(parts) == 4 {
		g.mu.Lock()
		_, rec := g.records[parts[1]+"/"+parts[3]]
		tun := g.tunnels[parts[3]]
		g.mu.Unlock()
		switch {
		case parts[2] == "dns_records" && !rec:
			cfDelWrite(w, 404, false, nil, 81044, "Record does not exist.")
			return
		case parts[2] == "cfd_tunnel" && !tun:
			cfDelWrite(w, 404, false, nil, 1003, "Tunnel not found")
			return
		}
	}
	g.cfDelFakeAPI.ServeHTTP(w, r)
}

// F73162: a delete that Cloudflare refused ("active connections", usual while a
// connector has just been stopped) had already removed the DNS record. Every
// retry then failed on the missing record, and after that on the missing
// tunnel, so the tunnel could never be removed from the panel.
func TestTunnelDeleteCanBeRetried(t *testing.T) {
	setup := func(t *testing.T) (*cfDelFakeAPI, func() (int, string)) {
		t.Cleanup(cfDelClearState)
		f := newCFDelFakeAPI()
		cfDelInstall(t, f)
		http.DefaultTransport = cfDelTransport{h: goneAPI{f}} // restored by cfDelInstall
		f.addTunnel("tun", "a.example.com", "z1", "rec")
		cfDelSetState(cloudflareTunnel{ID: "tun", Name: "a", Hostname: "a.example.com", ZoneID: "z1", DNSRecordID: "rec"})
		s := testServer()
		return f, func() (int, string) {
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/cloudflare/tunnels/tun", nil))
			return rec.Code, strings.TrimSpace(rec.Body.String())
		}
	}
	gone := func(t *testing.T, f *cfDelFakeAPI, code int, body string) {
		t.Helper()
		t.Logf("EXPECTED: 200, tunnel gone from the panel and from Cloudflare, no DNS record\nACTUAL: %d %s, panel=%v tunnel=%v records=%d",
			code, body, cfDelStateHas("tun"), f.hasTunnel("tun"), f.recordsFor("a.example.com"))
		if code != 200 || cfDelStateHas("tun") || f.hasTunnel("tun") || f.recordsFor("a.example.com") != 0 {
			t.Fatal("PROBLEM CONFIRMED")
		}
		t.Log("PROBLEM NOT REPRODUCED")
	}
	t.Run("control", func(t *testing.T) {
		f, del := setup(t)
		if code, body := del(); code != 200 || cfDelStateHas("tun") || f.recordsFor("a.example.com") != 0 {
			t.Fatalf("control: %d %s", code, body)
		}
		t.Log("CONTROL OK")
	})
	t.Run("tunnel refused first", func(t *testing.T) {
		f, del := setup(t)
		busy := true
		f.connected["tun"] = func() bool { return busy }
		if code, _ := del(); code != 502 || !cfDelStateHas("tun") {
			t.Fatalf("control: a refused delete must be reported and kept: %d", code)
		}
		if f.recordsFor("a.example.com") != 1 {
			t.Log("the DNS record went although the tunnel stayed")
		}
		busy = false
		code, body := del()
		gone(t, f, code, body)
	})
	t.Run("DNS record refused first", func(t *testing.T) {
		f, del := setup(t)
		f.dnsDelFails = true
		if code, _ := del(); code != 502 || !cfDelStateHas("tun") {
			t.Fatalf("control: a failed DNS delete must be reported and kept: %d", code)
		}
		f.dnsDelFails = false
		code, body := del()
		gone(t, f, code, body)
	})
	t.Run("404 for a bad path is not gone", func(t *testing.T) {
		f, del := setup(t)
		http.DefaultTransport = cfDelTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cfDelWrite(w, 404, false, nil, 7003, "Could not route to the account")
		})}
		if code, body := del(); code != 502 || !cfDelStateHas("tun") || !f.hasTunnel("tun") {
			t.Fatalf("a wrong account ID dropped the tunnel from the panel: %d %s", code, body)
		}
	})
	t.Run("both already deleted at Cloudflare", func(t *testing.T) {
		f, del := setup(t)
		f.tunnels, f.records = map[string]bool{}, map[string]cfDelRecord{}
		code, body := del()
		gone(t, f, code, body)
	})
}
