package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSoftwareDocker answers every docker call with the shell script that
// script returns for its joined arguments, and records the calls.
func fakeSoftwareDocker(t *testing.T, script func(call string) string) *[]string {
	t.Helper()
	calls := []string{}
	orig := softwareComposeCommand
	softwareComposeCommand = func(name string, args ...string) *exec.Cmd {
		call := name + " " + strings.Join(args, " ")
		calls = append(calls, call)
		return exec.Command("sh", "-c", script(call))
	}
	t.Cleanup(func() { softwareComposeCommand = orig })
	return &calls
}

func hasCall(calls []string, parts ...string) bool {
	for _, c := range calls {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(c, p)
		}
		if ok {
			return true
		}
	}
	return false
}

// F73000: tar wrote straight to the backup's final name, so a run that failed
// half-way left a truncated archive that the panel listed as a backup.
func TestSoftwareFailedBackupIsNotListed(t *testing.T) {
	inst := softwareInstanceForTest(t, "kuma")
	dir := filepath.Join(softwareBackupRoot, "kuma")
	fail := false
	fakeSoftwareDocker(t, func(call string) string {
		i := strings.Index(call, " sh -c ")
		if i < 0 {
			return "true"
		}
		sh := strings.ReplaceAll(call[i+len(" sh -c "):], "/backup/", dir+"/")
		// tar stand-in: write part of the archive, then succeed or fail.
		result := "true"
		if fail {
			result = "false"
		}
		return `tar() { echo partial > "$2"; ` + result + `; }; ` + sh
	})
	count := func() int {
		items, err := listSoftwareBackups(inst)
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	resp, err := createSoftwareBackup(inst)
	if err != nil || count() != 1 || len(resp.Files) != 1 {
		t.Fatalf("control: err=%v listed=%d files=%v", err, count(), resp.Files)
	}
	if _, err := os.Stat(resp.Files[0]); err != nil {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK")
	if err := os.Remove(resp.Files[0]); err != nil {
		t.Fatal(err)
	}
	fail = true
	if _, err := createSoftwareBackup(inst); err == nil {
		t.Fatal("control: the failing backup reported success")
	}
	left, _ := os.ReadDir(dir)
	t.Logf("EXPECTED: 0 backups listed, 0 files left\nACTUAL: %d and %d", count(), len(left))
	if count() != 0 || len(left) != 0 {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

func installSoftwareForTest(s *Server, body string) int {
	rec := httptest.NewRecorder()
	s.handleSoftwareInstall(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/software", strings.NewReader(body))))
	return rec.Code
}

// F73001: a failed `compose up` can have started part of the services. Only the
// instance directory was removed, so those containers kept running with nothing
// in the panel to stop them, and the volume kept the discarded password.
func TestSoftwareFailedInstallRemovesItsContainers(t *testing.T) {
	for _, tc := range []struct {
		name, volumes       string
		up, wantDown, wantV bool
	}{
		{"control: a working install is left running", "true", true, false, false},
		{"new volumes go too", "true", false, true, true},
		{"a volume that was there before stays", "echo uwas-db_postgres-data", false, true, false},
		{"volumes unknown: they stay", "exit 1", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origRoot, origPort := softwareLibraryRoot, softwarePortAvailable
			softwareLibraryRoot = t.TempDir()
			softwarePortAvailable = func(int) bool { return true }
			t.Cleanup(func() { softwareLibraryRoot, softwarePortAvailable = origRoot, origPort })
			calls := fakeSoftwareDocker(t, func(call string) string {
				switch {
				case strings.Contains(call, "volume ls"):
					return tc.volumes
				case strings.Contains(call, " up -d") && !tc.up:
					return "echo port is already allocated; exit 1"
				}
				return "true"
			})
			code := installSoftwareForTest(testServer(), `{"template_id":"adminer-postgres","name":"db"}`)
			down := hasCall(*calls, "-p uwas-db", " down ")
			withV := hasCall(*calls, "-p uwas-db", " down ", " -v")
			t.Logf("EXPECTED: down=%v with volumes=%v\nACTUAL: down=%v with volumes=%v (HTTP %d)", tc.wantDown, tc.wantV, down, withV, code)
			if (code == http.StatusOK) != tc.up || down != tc.wantDown || withV != tc.wantV {
				t.Fatal("PROBLEM CONFIRMED")
			}
			if _, err := os.Stat(filepath.Join(softwareLibraryRoot, "db")); (err == nil) != tc.up {
				t.Fatalf("instance directory: %v", err)
			}
		})
	}
}

// F73002: n8n reads its public URL from the environment of its container.
// Connecting or disconnecting a domain only rewrote the compose file, so the
// running n8n kept handing out webhook URLs of the old name; the panel's
// Restart does not re-read the file either.
func TestN8NDomainChangeRecreatesContainer(t *testing.T) {
	inst := softwareInstanceForTest(t, "flow")
	inst.TemplateID = "n8n"
	if err := os.WriteFile(inst.ComposeFile, []byte(composeN8N(softwareInstallRequest{HostPort: 3001}, softwareTemplate{WebPort: 5678})), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveSoftwareInstance(inst); err != nil {
		t.Fatal(err)
	}
	running, upFails := true, false
	live := "" // WEBHOOK_URL of the running container
	calls := fakeSoftwareDocker(t, func(call string) string {
		switch {
		case strings.HasSuffix(call, " ps -q") && running:
			return "echo c1"
		case strings.HasSuffix(call, " up -d"):
			if upFails {
				return "exit 1"
			}
			data, _ := os.ReadFile(inst.ComposeFile)
			_, rest, _ := strings.Cut(string(data), "WEBHOOK_URL=")
			live, _, _ = strings.Cut(rest, "\n")
		}
		return "true"
	})
	s := testServer()
	do := func(method string, h http.HandlerFunc) int {
		req := httptest.NewRequest(method, "/api/v1/software/flow/domain", strings.NewReader(`{"domain":"flow.example.com"}`))
		req.SetPathValue("name", "flow")
		rec := httptest.NewRecorder()
		h(rec, withAdminContext(req))
		return rec.Code
	}
	if c := do("POST", s.handleSoftwareDomainConnect); c != 200 {
		t.Fatalf("control: connect = %d", c)
	}
	if data, _ := os.ReadFile(inst.ComposeFile); !strings.Contains(string(data), "WEBHOOK_URL=https://flow.example.com/") {
		t.Fatal("control: compose file not updated")
	}
	t.Log("CONTROL OK")
	connected := live
	if c := do("DELETE", s.handleSoftwareDomainDisconnect); c != 200 {
		t.Fatalf("disconnect = %d", c)
	}
	t.Logf("EXPECTED: running n8n uses \"https://flow.example.com/\" then \"\"\nACTUAL: %q then %q", connected, live)
	if connected != "https://flow.example.com/" || live != "" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")

	// A stopped instance is not started by it: Start reads the file.
	running, *calls = false, nil
	if c := do("POST", s.handleSoftwareDomainConnect); c != 200 || hasCall(*calls, " up -d") {
		t.Errorf("stopped instance: HTTP %d, calls %v", c, *calls)
	}
	// A container that could not be recreated is reported.
	running, upFails = true, true
	if c := do("DELETE", s.handleSoftwareDomainDisconnect); c != 500 {
		t.Errorf("failed recreate = %d, want 500", c)
	}
}
