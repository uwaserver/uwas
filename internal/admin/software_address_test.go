package admin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Gitea showed clone addresses on localhost, and Vaultwarden did not know its
// address at all, after a domain was connected.
func TestSoftwareIsToldItsAddress(t *testing.T) {
	older := map[string]string{
		"gitea":       "services:\n  gitea:\n    image: gitea/gitea:latest\n    volumes:\n      - gitea-data:/data\nvolumes:\n  gitea-data:\n",
		"vaultwarden": "services:\n  vaultwarden:\n    image: vaultwarden/server:latest\n    volumes:\n      - vaultwarden-data:/data\nvolumes:\n  vaultwarden-data:\n",
	}
	for id, key := range map[string]string{"gitea": "GITEA__server__ROOT_URL", "vaultwarden": "DOMAIN"} {
		slash := ""
		if id == "gitea" {
			slash = "/"
		}
		tpl := findSoftwareTemplate(id)
		without := tpl.compose(softwareInstallRequest{HostPort: 3456}, *tpl)
		if strings.Contains(without, key) || strings.Contains(without, "environment:") {
			t.Errorf("%s without a domain was given an address, which overrides its own setting:\n%s", id, without)
		}
		with := tpl.compose(softwareInstallRequest{HostPort: 3456, Domain: "old.example.com"}, *tpl)
		own := strings.Replace(without, "    volumes:\n", "    environment:\n      - TZ=UTC\n    volumes:\n", 1)
		for name, doc := range map[string]string{"new": without, "connected before": with, "older release": older[id], "own environment": own} {
			inst := softwareInstance{TemplateID: id, Domain: "app.example.com", ComposeFile: filepath.Join(t.TempDir(), "c.yml")}
			if err := os.WriteFile(inst.ComposeFile, []byte(doc), 0600); err != nil {
				t.Fatal(err)
			}
			if err := updateSoftwareComposeDomain(inst); err != nil {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(inst.ComposeFile)
			env := composeEnvSeen(t, string(data))
			if env[key] != "https://app.example.com"+slash || (name == "own environment") != (env["TZ"] == "UTC") {
				t.Errorf("%s, %s, connected: %v\n%s", id, name, env, data)
			}
			inst.Domain = ""
			if err := updateSoftwareComposeDomain(inst); err != nil {
				t.Fatal(err)
			}
			want := doc
			if name == "connected before" {
				want = without
			}
			if data, _ = os.ReadFile(inst.ComposeFile); string(data) != want {
				t.Errorf("%s, %s, disconnected:\n%s\nwant:\n%s", id, name, data, want)
			}
		}
	}
}

func TestUpdateReplacesRemovedMinIOImage(t *testing.T) {
	inst := softwareInstance{TemplateID: "minio", ComposeFile: filepath.Join(t.TempDir(), "c.yml")}
	const old = "services:\n  minio:\n    image: minio/minio:latest\n"
	if err := os.WriteFile(inst.ComposeFile, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	undo, err := replaceRemovedSoftwareImage(inst)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(inst.ComposeFile); !strings.Contains(string(data), "image: pgsty/silo:latest\n") {
		t.Errorf("not replaced:\n%s", data)
	}
	undo()
	if data, _ := os.ReadFile(inst.ComposeFile); string(data) != old {
		t.Errorf("not put back:\n%s", data)
	}
}
