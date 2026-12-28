package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const f7341xBackup = "kuma-uptime-kuma-data-20260519T010203Z.tar.gz"

// f7341xServer has one software instance with one backup. Docker reports the
// instance's container in state and fails every call that contains fail.
func f7341xServer(t *testing.T, state, fail string) (*Server, *[]string) {
	t.Helper()
	softwareInstanceForTest(t, "kuma")
	if err := os.MkdirAll(filepath.Join(softwareBackupRoot, "kuma"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(softwareBackupRoot, "kuma", f7341xBackup), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := fakeSoftwareDocker(t, func(call string) string {
		switch {
		case fail != "" && strings.Contains(call, fail):
			return "echo boom; exit 1"
		case strings.Contains(call, " ps -q"):
			return "echo c1"
		case strings.Contains(call, "docker inspect"):
			return "echo " + state
		}
		return "true"
	})
	return testServer(), calls
}

func f7341xDo(h http.HandlerFunc, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", target, strings.NewReader(body))
	req.SetPathValue("name", "kuma")
	rec := httptest.NewRecorder()
	h(rec, withAdminContext(req))
	return rec
}

// F73412: restoring a backup started software the operator had stopped.
func TestSoftwareRestoreLeavesStoppedSoftwareStopped(t *testing.T) {
	const body = `{"backup":"` + f7341xBackup + `"}`
	for _, tc := range []struct {
		name, fail string
		code       int
	}{{"restored", "", 200}, {"restore fails", " sh -c ", 500}} {
		s, calls := f7341xServer(t, "running", tc.fail)
		if rec := f7341xDo(s.handleSoftwareRestore, "/", body); rec.Code != tc.code || !hasCall(*calls, " up -d") {
			t.Fatalf("control: %s: %d %s %q", tc.name, rec.Code, rec.Body, *calls)
		}
		t.Log("CONTROL OK")
		s, calls = f7341xServer(t, "exited", tc.fail)
		if rec := f7341xDo(s.handleSoftwareRestore, "/", body); rec.Code != tc.code || !hasCall(*calls, " sh -c ") {
			t.Fatalf("%s: %d %s %q", tc.name, rec.Code, rec.Body, *calls)
		}
		if hasCall(*calls, " up -d") {
			t.Errorf("PROBLEM CONFIRMED: %s: EXPECTED stopped software to stay stopped ACTUAL %q", tc.name, *calls)
		}
	}
}

// F73413: the audit log is documented to hold all admin actions, but a software
// operation that failed was not in it, also when it had already replaced or
// removed the data.
func TestSoftwareFailuresAreAudited(t *testing.T) {
	const restore = `{"backup":"` + f7341xBackup + `"}`
	for _, tc := range []struct {
		name, action, fail, target, body string
		h                                func(*Server) http.HandlerFunc
	}{
		{"backup", "software.backup", " sh -c ", "/", "", func(s *Server) http.HandlerFunc { return s.handleSoftwareBackup }},
		{"update", "software.update", " pull", "/", "", func(s *Server) http.HandlerFunc { return s.handleSoftwareUpdate }},
		{"restore: stop", "software.restore", " stop", "/", restore, func(s *Server) http.HandlerFunc { return s.handleSoftwareRestore }},
		{"restore: unpack", "software.restore", " sh -c ", "/", restore, func(s *Server) http.HandlerFunc { return s.handleSoftwareRestore }},
		{"restore: start", "software.restore", " up -d", "/", restore, func(s *Server) http.HandlerFunc { return s.handleSoftwareRestore }},
		{"delete: backup", "software.delete", " sh -c ", "/?volumes=true", "", func(s *Server) http.HandlerFunc { return s.handleSoftwareDelete }},
		{"delete: down", "software.delete", " down", "/", "", func(s *Server) http.HandlerFunc { return s.handleSoftwareDelete }},
		{"start", "software.start", " up -d", "/", "", func(s *Server) http.HandlerFunc { return s.handleSoftwareStart }},
		{"stop", "software.stop", " stop", "/", "", func(s *Server) http.HandlerFunc { return s.handleSoftwareStop }},
		{"restart", "software.restart", " restart", "/", "", func(s *Server) http.HandlerFunc { return s.handleSoftwareRestart }},
		{"install", "software.install", " up -d", "/", `{"template_id":"uptime-kuma","name":"other"}`, func(s *Server) http.HandlerFunc { return s.handleSoftwareInstall }},
	} {
		for _, fail := range []string{"", tc.fail} {
			s, calls := f7341xServer(t, "running", fail)
			rec := f7341xDo(tc.h(s), tc.target, tc.body)
			ok, failed := 0, 0
			for _, e := range s.auditBuf.Snapshot() {
				if e.Action == tc.action && e.Success {
					ok++
				} else if e.Action == tc.action {
					failed++
				}
			}
			if fail == "" {
				if rec.Code != 200 || ok != 1 || failed != 0 {
					t.Fatalf("control: %s: %d %s, %d ok %d failed", tc.name, rec.Code, rec.Body, ok, failed)
				}
				t.Log("CONTROL OK")
			} else if rec.Code != 500 {
				t.Fatalf("%s: %d %s %q", tc.name, rec.Code, rec.Body, *calls)
			} else if ok != 0 || failed != 1 {
				t.Errorf("PROBLEM CONFIRMED: %s failed: EXPECTED one failed %s entry ACTUAL %d failed, %d successful", tc.name, tc.action, failed, ok)
			}
		}
	}
}
