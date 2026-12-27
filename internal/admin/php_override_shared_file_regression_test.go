package admin

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// F73228: php.ini overrides of a domain defined in uwas.yaml, or in a file
// listing several domains, answered 500 "could not be persisted" and were gone
// after a restart: only a file holding that one domain was looked for.
func TestPHPOverridesSavedForDomainDefinedInSharedFile(t *testing.T) {
	const site = "host: a.example\ntype: static\nssl: {mode: \"off\"}\n"
	const list = "domains:\n  - {host: a.example, type: static, ssl: {mode: \"off\"}}\n  - {host: b.example, type: static, ssl: {mode: \"off\"}}\n"
	global := "global:\n  web_root: " + t.TempDir() + "\n  log_level: error\n"
	cases := []struct {
		name  string
		files map[string]string
	}{
		{"own file", map[string]string{"uwas.yaml": global, "domains.d/a.example.yaml": site}},
		{"main config", map[string]string{"uwas.yaml": global + list}},
		{"list file in domains.d", map[string]string{"uwas.yaml": global, "domains.d/sites.yaml": list}},
		{"included list file", map[string]string{"uwas.yaml": global + "include: [sites/all.yaml]\n", "sites/all.yaml": list}},
	}
	problem := false
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tc.files {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfgPath := filepath.Join(dir, "uwas.yaml")
			cfg, err := config.Load(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			domains := len(cfg.Domains)
			s := testServerFromConfig(t, cfg)
			s.configPath = cfgPath
			s.phpMgr = phpmanager.New(testLogger(t))
			t.Cleanup(s.phpMgr.StopAll)
			s.phpMgr.RegisterExistingDomain("a.example", "8.3", "unix:/run/php/x.sock", dir, nil)

			rec := serve(s, http.MethodPut, "/api/v1/php/domains/a.example/config", `{"key":"memory_limit","value":"512M"}`)
			loaded, err := config.Load(cfgPath)
			if err != nil {
				t.Fatalf("config no longer loads: %v", err)
			}
			got := ""
			for _, d := range loaded.Domains {
				if d.Host == "a.example" {
					got = d.PHP.ConfigOverrides["memory_limit"]
				} else if len(d.PHP.ConfigOverrides) != 0 {
					t.Errorf("%s got overrides too", d.Host)
				}
			}
			t.Logf("EXPECTED: 200, after restart 512M of %d domains\nACTUAL: %d, after restart %q of %d domains %s",
				domains, rec.Code, got, len(loaded.Domains), rec.Body.String())
			if rec.Code != 200 || got != "512M" || len(loaded.Domains) != domains {
				problem = problem || i > 0
				t.Error("override not stored")
			} else if i == 0 {
				t.Log("CONTROL OK")
			}
		})
	}
	if problem {
		t.Fatal("PROBLEM CONFIRMED: the override of a domain in a shared file is lost")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
