package admin

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

func findSoftwareTemplate(id string) *softwareTemplate {
	id = strings.TrimSpace(id)
	for i := range softwareTemplates {
		if softwareTemplates[i].ID == id {
			return &softwareTemplates[i]
		}
	}
	return nil
}

func listSoftwareInstances() ([]softwareInstance, error) {
	entries, err := os.ReadDir(softwareLibraryRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return []softwareInstance{}, nil
		}
		return nil, err
	}
	out := []softwareInstance{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		inst, err := loadSoftwareInstance(entry.Name())
		if err == nil {
			out = append(out, inst)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func loadSoftwareInstance(name string) (softwareInstance, error) {
	name = sanitizeSoftwareName(name)
	if name == "" {
		return softwareInstance{}, fmt.Errorf("invalid software name")
	}
	path := filepath.Join(softwareLibraryRoot, name, "uwas-software.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return softwareInstance{}, err
	}
	var inst softwareInstance
	if err := yaml.Unmarshal(data, &inst); err != nil {
		return softwareInstance{}, err
	}
	return inst, nil
}

func saveSoftwareInstance(inst softwareInstance) error {
	data, err := yaml.Marshal(&inst)
	if err != nil {
		return err
	}
	// Atomic replace: a failed write must not truncate the only record of
	// the instance (a truncated file makes it vanish from the list).
	return atomicWriteFile(filepath.Join(inst.Dir, "uwas-software.yaml"), data, 0600)
}

func updateSoftwareComposeDomain(inst softwareInstance) error {
	if !softwareHasAddressEnv(inst.TemplateID) || strings.TrimSpace(inst.ComposeFile) == "" {
		return nil
	}
	data, err := os.ReadFile(inst.ComposeFile)
	if err != nil {
		return err
	}
	updated := string(data)
	if inst.TemplateID == "n8n" { // its two lines are always there
		for _, e := range softwareAddressEnv(inst.TemplateID, inst.Domain) {
			updated, _ = replaceComposeEnvironmentLine(updated, e[0], e[1])
		}
	} else {
		updated = setComposeAddressEnv(updated, inst.TemplateID, inst.Domain)
	}
	if updated == string(data) {
		return nil
	}
	return atomicWriteFile(inst.ComposeFile, []byte(updated), 0600)
}

func softwareHasAddressEnv(templateID string) bool {
	return softwareAddressEnv(templateID, "x") != nil
}

// softwareAddressEnv is the environment that tells an application the address
// visitors use. Without it Gitea showed clone addresses on localhost, and
// Vaultwarden needs it for attachments and passkeys. Without a domain these two
// get none: Gitea writes it over the address in its own settings at every start.
func softwareAddressEnv(templateID, domain string) [][2]string {
	url := ""
	if domain != "" {
		url = "https://" + domain + "/"
	}
	switch {
	case templateID == "n8n":
		return [][2]string{{"N8N_HOST", domain}, {"WEBHOOK_URL", url}}
	case domain == "":
		return nil
	case templateID == "gitea":
		return [][2]string{{"GITEA__server__ROOT_URL", url}, {"GITEA__server__DOMAIN", domain}, {"GITEA__server__SSH_DOMAIN", domain}}
	case templateID == "vaultwarden":
		return [][2]string{{"DOMAIN", "https://" + domain}}
	}
	return nil
}

// setComposeAddressEnv writes the entries of softwareAddressEnv into the compose
// file of Gitea or Vaultwarden, or removes them when domain is empty. Files of
// older releases have no environment list.
func setComposeAddressEnv(doc, templateID, domain string) string {
	const header, volumes = "    environment:\n", "    volumes:\n"
	var kept strings.Builder
	for _, line := range strings.SplitAfter(doc, "\n") {
		own := false
		for _, e := range softwareAddressEnv(templateID, "x") {
			own = own || strings.HasPrefix(strings.TrimLeft(line, " "), "- "+e[0]+"=")
		}
		if !own {
			kept.WriteString(line)
		}
	}
	doc = strings.Replace(kept.String(), header+volumes, volumes, 1)
	entries := ""
	for _, e := range softwareAddressEnv(templateID, domain) {
		entries += "      - " + e[0] + "=" + e[1] + "\n"
	}
	if entries == "" {
		return doc
	}
	if strings.Contains(doc, "\n"+header) {
		return strings.Replace(doc, "\n"+header, "\n"+header+entries, 1)
	}
	return strings.Replace(doc, "\n"+volumes, "\n"+header+entries+volumes, 1)
}

func replaceComposeEnvironmentLine(data, key, value string) (string, bool) {
	lines := strings.SplitAfter(data, "\n")
	changed := false
	prefix := "- " + key + "="
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		indent := line[:len(line)-len(trimmed)]
		newline := ""
		if strings.HasSuffix(trimmed, "\r\n") {
			newline = "\r\n"
		} else if strings.HasSuffix(trimmed, "\n") {
			newline = "\n"
		}
		replacement := indent + prefix + value + newline
		if line != replacement {
			lines[i] = replacement
			changed = true
		}
	}
	return strings.Join(lines, ""), changed
}

func removeSoftwareInstanceDir(inst softwareInstance) error {
	root, err := filepath.Abs(softwareLibraryRoot)
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(inst.Dir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return err
	}
	if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return fmt.Errorf("refusing to remove path outside software library: %s", inst.Dir)
	}
	return os.RemoveAll(dir)
}

func sanitizeSoftwareName(name string) string {
	return strings.Trim(appNameLike(name), "-_")
}

func appNameLike(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_':
			b.WriteRune(r)
		case r == '.' || r == ' ' || r == '/':
			b.WriteByte('-')
		}
	}
	if b.Len() > 64 {
		return b.String()[:64]
	}
	return b.String()
}

func fillSoftwareSecrets(templateID string, env map[string]string) error {
	setDefault := func(k string) error {
		if strings.TrimSpace(env[k]) == "" {
			secret, err := randomHex(16)
			if err != nil {
				return fmt.Errorf("generate %s: %w", k, err)
			}
			env[k] = secret
		}
		return nil
	}
	switch templateID {
	case "adminer-postgres", "postgres":
		return setDefault("POSTGRES_PASSWORD")
	case "mysql":
		if err := setDefault("MYSQL_ROOT_PASSWORD"); err != nil {
			return err
		}
		return setDefault("MYSQL_PASSWORD")
	case "mariadb":
		if err := setDefault("MARIADB_ROOT_PASSWORD"); err != nil {
			return err
		}
		return setDefault("MARIADB_PASSWORD")
	case "minio":
		if strings.TrimSpace(env["MINIO_ROOT_USER"]) == "" {
			env["MINIO_ROOT_USER"] = "admin"
		}
		return setDefault("MINIO_ROOT_PASSWORD")
	}
	return nil
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	// crypto/rand.Read terminates the process on entropy failure in current Go
	// releases. Reading the exported Reader lets this request fail closed
	// without taking the admin server down.
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func envValue(req softwareInstallRequest, key, fallback string) string {
	if v := strings.TrimSpace(req.Env[key]); v != "" {
		return v
	}
	return fallback
}
