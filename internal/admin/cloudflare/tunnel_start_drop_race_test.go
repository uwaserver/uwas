package cloudflare

// Regression test for F69000: a TunnelStart that looked the tunnel up before a
// concurrent TunnelDelete, Disconnect or Connect dropped it must not leave a
// connector running for a tunnel no longer in state (TunnelStop would answer
// 404, so nothing could stop it). The start is parked inside deps.TunnelStart,
// the dropping handler runs to completion or is observed blocked on the state
// lock, then the start resumes.

import (
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

type parkedStartDeps struct {
	*tsDeps
	entered chan struct{}
	release chan struct{}
}

func (d *parkedStartDeps) TunnelStart(id, token string) error {
	if d.entered != nil {
		close(d.entered)
		d.entered = nil
		<-d.release
	}
	return d.tsDeps.TunnelStart(id, token)
}

func handlerBlockedOnStateLock(fn string) bool {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	for _, g := range strings.Split(string(buf[:n]), "\n\n") {
		if strings.Contains(g, "(*Handler)."+fn) && strings.Contains(g, "sync.(*Mutex).Lock") {
			return true
		}
	}
	return false
}

func TestTunnelStartRacingDropLeavesNoOrphan(t *testing.T) {
	drops := map[string]func(h *Handler){
		"TunnelDelete": func(h *Handler) { h.TunnelDelete(httptest.NewRecorder(), tsReq("DELETE", "", "t1")) },
		"Disconnect":   func(h *Handler) { h.Disconnect(httptest.NewRecorder(), tsReq("POST", "", "")) },
		"Connect": func(h *Handler) {
			h.Connect(httptest.NewRecorder(), tsReq("POST", `{"token":"new","account_id":"acc2"}`, ""))
		},
	}
	for name, drop := range drops {
		t.Run(name, func(t *testing.T) {
			inner := newTSDeps(&State{Token: "tok", AccountID: "acc", Connected: true,
				Tunnels: []Tunnel{{ID: "t1", Name: "one", Hostname: "a.example.com", LocalTarget: "ssh://localhost:22", ConnectorToken: "ct"}}})
			d := &parkedStartDeps{tsDeps: inner, entered: make(chan struct{}), release: make(chan struct{})}
			entered := d.entered
			h := New(d)

			startDone := make(chan struct{})
			go func() {
				defer close(startDone)
				h.TunnelStart(httptest.NewRecorder(), tsReq("POST", "", "t1"))
			}()
			<-entered

			dropDone := make(chan struct{})
			go func() {
				defer close(dropDone)
				drop(h)
			}()
			for {
				select {
				case <-dropDone:
				default:
					if !handlerBlockedOnStateLock(name) {
						runtime.Gosched()
						continue
					}
				}
				break
			}
			close(d.release)
			<-startDone
			<-dropDone

			inState := false
			if st := inner.LoadCloudflareState(); st != nil {
				for _, tn := range st.Tunnels {
					if tn.ID == "t1" {
						inState = true
					}
				}
			}
			if inner.isRunning("t1") && !inState {
				rec := httptest.NewRecorder()
				h.TunnelStop(rec, tsReq("POST", "", "t1"))
				t.Fatalf("%s racing a start left t1's connector running with t1 gone from state (TunnelStop answers %d)", name, rec.Code)
			}
		})
	}
}
