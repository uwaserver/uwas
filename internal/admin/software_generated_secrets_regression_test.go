package admin

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73244: a password left empty is generated ("auto-generated if empty"), but
// neither the answer nor the panel said what it was: the MinIO console or the
// new database could not be used without reading a root-only file over SSH.
func TestSoftwareInstallReturnsGeneratedSecrets(t *testing.T) {
	origRoot := softwareLibraryRoot
	softwareLibraryRoot = t.TempDir()
	t.Cleanup(func() { softwareLibraryRoot = origRoot })
	stubSoftwareCompose(t, "", 0)
	s := testServer()
	install := func(body string) (map[string]string, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.handleSoftwareInstall(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/software/install", strings.NewReader(body))))
		var got struct {
			Name      string            `json:"name"`
			Generated map[string]string `json:"generated_env"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
			t.Fatalf("install: %d %s", rec.Code, rec.Body)
		}
		compose, err := os.ReadFile(filepath.Join(softwareLibraryRoot, got.Name, "docker-compose.yml"))
		if err != nil {
			t.Fatal(err)
		}
		return got.Generated, string(compose)
	}

	// Typed in by the operator: nothing to report.
	gen, compose := install(`{"template_id":"mysql","name":"typed","env":{"MYSQL_PASSWORD":"typed-pw","MYSQL_ROOT_PASSWORD":"typed-root"}}`)
	if len(gen) != 0 || !strings.Contains(compose, "typed-pw") {
		t.Fatalf("control: generated %v", gen)
	}
	t.Log("CONTROL OK")

	gen, compose = install(`{"template_id":"mysql","name":"auto","env":{"MYSQL_PASSWORD":"typed-pw","MYSQL_ROOT_PASSWORD":""}}`)
	pw := gen["MYSQL_ROOT_PASSWORD"]
	if len(gen) != 1 || pw == "" || !strings.Contains(compose, pw) {
		t.Errorf("EXPECTED: the generated MYSQL_ROOT_PASSWORD\nACTUAL: %v\nPROBLEM CONFIRMED", gen)
	}
	meta, err := os.ReadFile(filepath.Join(softwareLibraryRoot, "auto", "uwas-software.yaml"))
	if err != nil || (pw != "" && strings.Contains(string(meta), pw)) {
		t.Errorf("the instance metadata must not hold the secret (%v)", err)
	}
}
