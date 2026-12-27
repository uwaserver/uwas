package admin

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/dnsmanager"
)

func settingsServer(t *testing.T, yaml string) *Server {
	t.Helper()
	path := filepath.Join(t.TempDir(), "uwas.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := testServerFromConfig(t, cfg)
	s.configPath = path
	return s
}

func readSettings(t *testing.T, s *Server) map[string]any {
	t.Helper()
	rec := serve(s, http.MethodGet, "/api/v1/settings", "")
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
		t.Fatalf("settings: %d %v", rec.Code, err)
	}
	return got
}

// F73223: twelve settings the page edits were accepted by PUT but missing from
// GET, so the page showed them empty although they were stored.
func TestSettingsGetReturnsEverySettingPutStores(t *testing.T) {
	s := settingsServer(t, "global:\n  log_level: error\n")
	put := map[string]any{
		"global.backup.sftp.host":             "backup.example", // control: always returned
		"global.backup.sftp.key_file":         "/root/.ssh/id_backup",
		"global.backup.sftp.remote_path":      "/backups/uwas",
		"global.backup.sftp.password":         "sftp-password",
		"global.backup.s3.access_key":         "AKIAEXAMPLE",
		"global.backup.s3.secret_key":         "s3-secret-value",
		"global.cache.disk_limit":             "2GB",
		"global.cache.grace_ttl":              120,
		"global.cache.stale_while_revalidate": true,
		"global.cache.purge_key":              "purge-key-value",
		"global.mcp.listen":                   "127.0.0.1:9444",
		"global.acme.on_demand":               true,
		"global.acme.on_demand_ask":           "http://127.0.0.1:9000/ask",
	}
	if rec := serve(s, http.MethodPut, "/api/v1/settings", string(mustJSON(put))); rec.Code != 200 {
		t.Fatalf("put = %d %s", rec.Code, rec.Body.String())
	}
	got := readSettings(t, s)
	if got["global.backup.sftp.host"] != "backup.example" {
		t.Fatal("control failed")
	}
	t.Log("CONTROL OK")
	secret := map[string]string{
		"global.backup.sftp.password": "****word", "global.backup.s3.access_key": "****MPLE",
		"global.backup.s3.secret_key": "****alue", "global.cache.purge_key": "****alue",
	}
	bad := 0
	for key, want := range put {
		if m, ok := secret[key]; ok {
			want = m
		}
		if n, ok := want.(int); ok {
			want = float64(n)
		}
		if got[key] != want {
			bad++
			t.Logf("EXPECTED: %s = %v\nACTUAL: %v", key, want, got[key])
		}
	}
	if bad > 0 {
		t.Fatalf("PROBLEM CONFIRMED: %d stored settings are not returned", bad)
	}
	// Sending the shown form back must not replace a secret with its mask.
	back := map[string]any{}
	for key := range put {
		back[key] = got[key]
	}
	if rec := serve(s, http.MethodPut, "/api/v1/settings", string(mustJSON(back))); rec.Code != 200 {
		t.Fatalf("put back = %d %s", rec.Code, rec.Body.String())
	}
	b := s.config.Global.Backup
	if b.SFTP.Password != "sftp-password" || b.S3.SecretKey != "s3-secret-value" || b.S3.AccessKey != "AKIAEXAMPLE" || s.config.Global.Cache.PurgeKey != "purge-key-value" {
		t.Error("a masked secret was stored")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73224: the panel saves Route53 keys as access_key_id/secret_access_key, the
// DNS code reads access_key/secret_key, and the loader fills those only while
// they are empty. New keys entered in the panel were therefore stored and shown
// but the old ones stayed in use.
func TestRoute53KeysFromSettingsAreTheOnesUsed(t *testing.T) {
	const base = "global:\n  log_level: error\n  acme:\n    dns_provider: route53\n"
	inUse := func(s *Server) [2]string {
		c := s.config.Global.ACME.DNSCredentials
		return [2]string{c["access_key"], c["secret_key"]}
	}
	save := func(t *testing.T, s *Server, id, key string) {
		t.Helper()
		body := string(mustJSON(map[string]string{
			"global.acme.dns_credentials.access_key_id":     id,
			"global.acme.dns_credentials.secret_access_key": key,
		}))
		if rec := serve(s, http.MethodPut, "/api/v1/settings", body); rec.Code != 200 {
			t.Fatalf("put = %d %s", rec.Code, rec.Body.String())
		}
	}
	restart := func(t *testing.T, s *Server) *Server {
		t.Helper()
		cfg, err := config.Load(s.configPath)
		if err != nil {
			t.Fatal(err)
		}
		next := testServerFromConfig(t, cfg)
		next.configPath = s.configPath
		return next
	}

	first := settingsServer(t, base)
	save(t, first, "OLD-ID", "old-key")
	if got := inUse(restart(t, first)); got != [2]string{"OLD-ID", "old-key"} {
		t.Fatalf("control: first keys in use = %v", got)
	}
	t.Log("CONTROL OK")

	problem := false
	check := func(name string, got, want any) {
		t.Logf("EXPECTED: %s = %v\nACTUAL: %v", name, want, got)
		if got != want {
			problem = true
		}
	}
	if _, ok := first.getDNSProvider().(*dnsmanager.Route53Provider); !ok {
		check("provider right after saving", false, true)
	}
	s := restart(t, first)
	save(t, s, "NEW-ID", "new-key")
	check("keys in use after replacing them", inUse(restart(t, s)), [2]string{"NEW-ID", "new-key"})

	hand := settingsServer(t, base+"    dns_credentials: {access_key: HAND-ID, secret_key: hand-key}\n")
	check("shown ID of keys written by hand", readSettings(t, hand)["global.acme.dns_credentials.access_key_id"], "****D-ID")
	save(t, hand, "NEW-ID", "new-key")
	check("keys in use over hand-written ones", inUse(restart(t, hand)), [2]string{"NEW-ID", "new-key"})
	save(t, hand, "", "")
	check("keys in use after clearing them", inUse(restart(t, hand)), [2]string{"", ""})
	if problem {
		t.Fatal("PROBLEM CONFIRMED: the Route53 keys saved in the panel are not the ones used")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
