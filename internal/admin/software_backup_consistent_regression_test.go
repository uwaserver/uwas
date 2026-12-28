package admin

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

func f73451Index(calls []string, part string) int {
	return slices.IndexFunc(calls, func(c string) bool { return strings.Contains(c, part) })
}

// F73451: volumes were archived while the software wrote to them.
func TestSoftwareBackupStopsRunningSoftware(t *testing.T) {
	const tar, stop, start = " sh -c ", " stop", " start"
	for _, tc := range []struct {
		name, state, fail string
		code              int
		stopped           bool
	}{
		{"running", "running", "", 200, true},
		{"crashing", "restarting", "", 200, true},
		{"stopped by the operator", "exited", "", 200, false},
		{"archive fails", "running", tar, 500, true},
		{"start fails", "running", start, 500, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, calls := f7341xServer(t, tc.state, tc.fail)
			rec := f7341xDo(s.handleSoftwareBackup, "/", "")
			iStop, iTar, iStart := f73451Index(*calls, stop), f73451Index(*calls, tar), f73451Index(*calls, start)
			if rec.Code != tc.code || iTar < 0 {
				t.Fatalf("%d %s %q", rec.Code, rec.Body, *calls)
			}
			if tc.stopped && (iStop < 0 || iStop > iTar || iStart < iTar) {
				t.Errorf("want stop, archive, start; got %q", *calls)
			}
			if !tc.stopped && (iStop >= 0 || iStart >= 0) {
				t.Errorf("stopped software was touched: %q", *calls)
			}
			if tc.fail == start && !strings.Contains(rec.Body.String(), "could not be started again") {
				t.Errorf("answer hides that the software is down: %s", rec.Body)
			}
		})
	}
}

// The archive image is fetched before the software goes down, and a failed
// download does not stop it at all.
func TestSoftwareBackupPullsImageFirst(t *testing.T) {
	inst := softwareInstanceForTest(t, "kuma")
	calls := fakeSoftwareDocker(t, func(call string) string {
		if strings.Contains(call, " ps -q") {
			return "echo c1"
		}
		if strings.Contains(call, "docker inspect") {
			return "echo running"
		}
		if strings.Contains(call, "image inspect") || strings.HasPrefix(call, "docker pull") {
			return "exit 1"
		}
		return "true"
	})
	if _, err := createSoftwareBackup(inst); err == nil || !hasCall(*calls, "docker pull") || hasCall(*calls, " stop") {
		t.Fatalf("err=%v calls=%q", err, *calls)
	}
}

// A domain connected while the software is down changes the compose file; a
// plain "start" would keep the old environment.
func TestSoftwareBackupAppliesComposeChange(t *testing.T) {
	inst := softwareInstanceForTest(t, "kuma")
	calls := fakeSoftwareDocker(t, func(call string) string {
		switch {
		case strings.Contains(call, " ps -q"):
			return "echo c1"
		case strings.Contains(call, "docker inspect"):
			return "echo running"
		case strings.Contains(call, " sh -c "):
			data, err := os.ReadFile(inst.ComposeFile)
			if err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(inst.ComposeFile, append(data, "# changed\n"...), 0o600); err != nil {
				t.Error(err)
			}
		}
		return "true"
	})
	if _, err := createSoftwareBackup(inst); err != nil || !hasCall(*calls, " up -d") {
		t.Fatalf("err=%v calls=%q", err, *calls)
	}
}

// Removing software with its volumes does not start it in between, and brings
// it back when the backup or the removal fails.
func TestSoftwareDeleteWithVolumesStopsForBackup(t *testing.T) {
	for _, tc := range []struct {
		fail  string
		code  int
		start bool
	}{{"", 200, false}, {" sh -c ", 500, true}, {" down", 500, true}} {
		s, calls := f7341xServer(t, "running", tc.fail)
		rec := f7341xDo(s.handleSoftwareDelete, "/?volumes=true", "")
		if rec.Code != tc.code || !hasCall(*calls, " stop") || hasCall(*calls, " start") != tc.start {
			t.Errorf("fail %q: %d %s %q", tc.fail, rec.Code, rec.Body, *calls)
		}
	}
}

// An update started during a backup would see stopped software and leave it so.
func TestSoftwareOperationsDoNotOverlap(t *testing.T) {
	s, calls := f7341xServer(t, "running", "")
	unlock := lockSoftware("kuma")
	for name, h := range map[string]http.HandlerFunc{
		"backup": s.handleSoftwareBackup, "update": s.handleSoftwareUpdate, "delete": s.handleSoftwareDelete,
		"start": s.handleSoftwareStart, "stop": s.handleSoftwareStop,
		"restore": s.handleSoftwareRestore,
	} {
		if rec := f7341xDo(h, "/", `{"backup":"`+f7341xBackup+`"}`); rec.Code != http.StatusConflict {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("docker was called: %q", *calls)
	}
	unlock()
	if rec := f7341xDo(s.handleSoftwareUpdate, "/", ""); rec.Code != 200 {
		t.Errorf("after the backup: %d %s", rec.Code, rec.Body)
	}
}
