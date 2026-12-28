package admin

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73320: the software was installed and running, but because its domain could
// not be attached the answer was an error without the generated passwords,
// which are told nowhere else.
func TestSoftwareInstallKeepsSecretsWhenDomainFails(t *testing.T) {
	origRoot := softwareLibraryRoot
	softwareLibraryRoot = t.TempDir()
	t.Cleanup(func() { softwareLibraryRoot = origRoot })
	stubSoftwareCompose(t, "", 0)
	s := testServer()
	install := func(name, domain string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		body := fmt.Sprintf(`{"template_id":"minio","name":%q,"host_port":%d,"domain":%q}`, name, freeTCPPort(t), domain)
		s.handleSoftwareInstall(rec, withAdminContext(httptest.NewRequest("POST", "/api/v1/software/install", strings.NewReader(body))))
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return rec.Code, got
	}
	code, got := install("one", "free.example.com")
	if code != 200 || got["generated_env"] == nil || got["warning"] != nil || got["domain"] != "free.example.com" {
		t.Fatalf("control: %d %v", code, got)
	}
	t.Log("CONTROL OK")
	// The configuration cannot be written: its directory is a file.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.configPath = filepath.Join(file, "uwas.yaml")
	code, got = install("two", "second.example.com")
	warning, _ := got["warning"].(string)
	if code != 200 || got["generated_env"] == nil || !strings.Contains(warning, "second.example.com") || got["domain"] != nil {
		t.Errorf("EXPECTED: 200 with the passwords and a warning about the domain\nACTUAL: %d %v\nPROBLEM CONFIRMED", code, got)
	}
}
